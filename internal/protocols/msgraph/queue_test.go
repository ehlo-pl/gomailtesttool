//go:build !integration
// +build !integration

package msgraph

import (
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
)

func readBody(t *testing.T, r *http.Request) []byte {
	var rd io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			t.Error(err)
			return nil
		}
		rd = zr
	}
	data, _ := io.ReadAll(rd)
	return data
}

// queuedAndDirect returns the request that a direct send makes and the one
// made by delivering the queued message.
func queuedAndDirect(t *testing.T, cfg *Config) (direct, queued []byte, contentType string) {
	t.Helper()
	var bodies [][]byte
	client := newFakeGraph(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/users/a@example.com/sendMail") {
			t.Errorf("path %s", r.URL.Path)
		}
		contentType = r.Header.Get("Content-Type")
		bodies = append(bodies, readBody(t, r))
		w.WriteHeader(http.StatusAccepted)
	})
	if err := SendEmail(t.Context(), client, cfg.Mailbox, cfg.To, cfg.Cc, cfg.Bcc, cfg.Subject, cfg.Body, cfg.BodyHTML, cfg.AttachmentFiles, cfg, nil); err != nil {
		t.Fatal(err)
	}
	m, err := BuildQueued(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range cfg.AttachmentFiles { // the queue must not need the file any more
		_ = os.Remove(f)
	}
	sender, err := NewQueueSender(client, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Send(t.Context(), send.Message{Raw: m.Raw}); err != nil {
		t.Fatal(err)
	}
	return bodies[0], bodies[1], contentType
}

func TestQueue_SendsSameRequestAsDirect(t *testing.T) {
	file := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(file, []byte("attached"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := NewConfig()
	cfg.Mailbox, cfg.To, cfg.Bcc = "a@example.com", stringSlice{"b@example.com"}, stringSlice{"hidden@example.com"}
	cfg.Subject, cfg.Body, cfg.Priority = "Zażółć", "hello", "high"
	cfg.AttachmentFiles, cfg.Headers, cfg.SaveToSent = stringSlice{file}, []string{"X-Test: 1"}, true

	direct, queued, contentType := queuedAndDirect(t, cfg)
	normal := func(data []byte) string {
		var v any
		if err := json.Unmarshal(data, &v); err != nil {
			t.Fatalf("%v: %s", err, data)
		}
		out, _ := json.Marshal(v)
		return string(out)
	}
	if normal(direct) != normal(queued) || contentType != "application/json" {
		t.Fatalf("content type %s\ndirect: %s\nqueued: %s", contentType, direct, queued)
	}
	for _, want := range []string{"note.txt", "hidden@example.com", "X-Test"} {
		if !strings.Contains(string(queued), want) {
			t.Errorf("request lacks %q", want)
		}
	}
}

func TestQueue_MIME(t *testing.T) {
	eml := "From: a@example.com\r\nTo: b@example.com\r\nMessage-ID: <id@example.com>\r\nSubject: raw\r\n\r\nbody\r\n"
	file := filepath.Join(t.TempDir(), "m.eml")
	if err := os.WriteFile(file, []byte(eml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := NewConfig()
	cfg.Mailbox, cfg.MIMEBase64 = "a@example.com", file
	direct, queued, contentType := queuedAndDirect(t, cfg)
	if string(queued) != base64.StdEncoding.EncodeToString([]byte(eml)) || string(direct) != string(queued) || contentType != "text/plain" {
		t.Fatalf("%s: %s", contentType, queued)
	}
	m, _ := BuildQueued(cfg)
	if m.MessageID != "id@example.com" || m.Subject != "raw" || len(m.To) != 1 {
		t.Fatalf("message %+v", m)
	}
}

func TestQueueSender_Verdicts(t *testing.T) {
	tests := []struct {
		status int
		code   string
		want   send.Disposition
	}{
		{400, "ErrorInvalidRecipients", send.Permanent},
		{401, "InvalidAuthenticationToken", send.Refused},
		{403, "ErrorAccessDenied", send.Refused},
		{403, "ErrorSendAsDenied", send.Permanent},
		{500, "InternalServerError", send.Temporary},
	}
	for _, tt := range tests {
		client := newFakeGraph(t, func(w http.ResponseWriter, _ *http.Request) { writeGraphError(w, tt.status, tt.code) })
		sender, _ := NewQueueSender(client, &Config{Mailbox: "a@example.com"})
		_, err := sender.Send(t.Context(), send.Message{Raw: []byte(`{"message":{}}`)})
		if err == nil || send.VerdictOf(err).Disposition != tt.want {
			t.Errorf("%d %s: %+v (%v), want %v", tt.status, tt.code, send.VerdictOf(err), err, tt.want)
		}
	}
	if v := graphVerdict(newTestODataError(429, "TooManyRequests", "17")); v != (send.Verdict{Disposition: send.Overloaded, RetryAfter: 17 * time.Second}) {
		t.Errorf("429: %+v", v)
	}
}

func TestValidate_QueueNeedsNoCredentials(t *testing.T) {
	cfg := NewConfig()
	cfg.Action, cfg.Mailbox = ActionSendMail, "a@example.com"
	if err := validateConfiguration(cfg); err == nil {
		t.Fatal("direct send without credentials was accepted")
	}
	cfg.Queue.Mode = queue.ModeAlways
	if err := validateConfiguration(cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Queue.DB = filepath.Join(t.TempDir(), "q.db")
	cfg.To = stringSlice{"b@example.com"}
	if err := enqueueMail(t.Context(), cfg, nil); err != nil {
		t.Fatal(err)
	}
	store, err := queue.Open(t.Context(), cfg.Queue.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if m, err := store.Claim(t.Context(), "msgraph:a@example.com", time.Minute); err != nil || m == nil {
		t.Fatalf("stored message: %v %v", m, err)
	}
}

// On the command line nothing may be there to deliver a queued message, so the
// retries of the SDK come first.
func TestDirectSend_RetriesOnCommandLine(t *testing.T) {
	requests := 0
	client := newFakeGraph(t, func(w http.ResponseWriter, _ *http.Request) {
		if requests++; requests == 1 {
			w.Header().Set("Retry-After", "1")
			writeGraphError(w, 429, "TooManyRequests")
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	cfg := NewConfig()
	cfg.Mailbox, cfg.To = "a@example.com", stringSlice{"b@example.com"}
	var err error
	if cfg.Prepared, err = BuildQueued(cfg); err != nil {
		t.Fatal(err)
	}
	if err := SendEmail(t.Context(), client, cfg.Mailbox, cfg.To, nil, nil, "", "", "", nil, cfg, nil); err != nil || requests != 2 {
		t.Errorf("%v after %d requests", err, requests)
	}
}

// In serve, throttling must come back at once instead of after the
// waits built into the SDK.
func TestDirectSend_Verdicts(t *testing.T) {
	for status, want := range map[int]send.Disposition{429: send.Overloaded, 503: send.Overloaded, 403: send.Refused, 400: send.Permanent} {
		requests := 0
		client := newFakeGraph(t, func(w http.ResponseWriter, _ *http.Request) {
			requests++
			w.Header().Set("Retry-After", "30")
			writeGraphError(w, status, "Code")
		})
		cfg := NewConfig()
		cfg.Mailbox, cfg.To = "a@example.com", stringSlice{"b@example.com"}
		var err error
		if cfg.Prepared, err = BuildQueued(cfg); err != nil {
			t.Fatal(err)
		}
		cfg.QueueTakesOver = true
		err = SendEmail(t.Context(), client, cfg.Mailbox, cfg.To, nil, nil, "", "", "", nil, cfg, nil)
		if err == nil || send.VerdictOf(err).Disposition != want || requests != 1 {
			t.Errorf("%d: %+v (%v) after %d requests, want %v", status, send.VerdictOf(err), err, requests, want)
		}
	}
}
