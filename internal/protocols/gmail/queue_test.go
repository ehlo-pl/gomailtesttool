package gmail

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	gmailapi "google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"
)

func fakeGmail(t *testing.T, handler http.HandlerFunc) *gmailapi.Service {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	svc, err := gmailapi.NewService(t.Context(), option.WithHTTPClient(srv.Client()), option.WithEndpoint(srv.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestQueue_DeliversStoredMessage(t *testing.T) {
	file := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(file, []byte("attached"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := NewConfig()
	cfg.Mailbox, cfg.To, cfg.Bcc = "A@example.com", stringSlice{"b@example.com"}, stringSlice{"hidden@example.com"}
	cfg.AttachmentFiles = stringSlice{file}
	m, err := BuildQueued(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(file)
	if m.Route != "gmail:a@example.com" || m.MessageID == "" || len(m.To) != 2 {
		t.Fatalf("message %+v", m)
	}

	var got string
	svc := fakeGmail(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Raw string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := base64.URLEncoding.DecodeString(body.Raw)
		got = r.URL.Path + "\n" + string(raw)
		_, _ = io.WriteString(w, `{"id":"g1"}`)
	})
	sender, err := NewQueueSender(svc, cfg)
	if err != nil {
		t.Fatal(err)
	}
	res, err := sender.Send(t.Context(), send.Message{Raw: m.Raw})
	if err != nil || res.ServerResponse != "Gmail ID g1" {
		t.Fatalf("%+v %v", res, err)
	}
	if got != "/gmail/v1/users/me/messages/send\n"+string(m.Raw) || !strings.Contains(got, "note.txt") || !strings.Contains(got, "hidden@example.com") {
		t.Fatalf("request: %s", got)
	}
}

func TestQueueSender_Verdicts(t *testing.T) {
	for status, want := range map[int]send.Verdict{
		400: {Disposition: send.Permanent},
		401: {Disposition: send.Refused, RetryAfter: 9 * time.Second},
		403: {Disposition: send.Refused, RetryAfter: 9 * time.Second},
		429: {Disposition: send.Overloaded, RetryAfter: 9 * time.Second},
	} {
		svc := fakeGmail(t, func(w http.ResponseWriter, _ *http.Request) {
			if want.RetryAfter > 0 {
				w.Header().Set("Retry-After", "9")
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":{"message":"refused"}}`)
		})
		sender, _ := NewQueueSender(svc, &Config{Mailbox: "a@example.com"})
		_, err := sender.Send(t.Context(), send.Message{Raw: []byte("x")})
		if err == nil || send.VerdictOf(err) != want {
			t.Errorf("%d: %+v (%v), want %+v", status, send.VerdictOf(err), err, want)
		}
	}
}

func TestValidate_QueueNeedsOnlyMailbox(t *testing.T) {
	cfg := NewConfig()
	cfg.Action, cfg.Queue.Mode, cfg.To = ActionSendMail, queue.ModeAlways, stringSlice{"b@example.com"}
	if err := validateConfiguration(cfg); err == nil {
		t.Fatal("--queue without mailbox was accepted")
	}
	cfg.Mailbox = "a@example.com"
	if err := validateConfiguration(cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Queue.Mode = queue.ModeAuto
	if err := validateConfiguration(cfg); err == nil {
		t.Fatal("direct send without credentials was accepted")
	}
}

// On the command line nothing may be there to deliver a queued message, so the
// usual retries come first.
func TestDirectSend_RetriesOnCommandLine(t *testing.T) {
	requests := 0
	svc := fakeGmail(t, func(w http.ResponseWriter, _ *http.Request) {
		if requests++; requests == 1 {
			w.WriteHeader(429)
			return
		}
		_, _ = io.WriteString(w, `{"id":"1"}`)
	})
	cfg := NewConfig()
	cfg.Mailbox, cfg.To, cfg.MaxRetries, cfg.RetryDelay = "a@example.com", stringSlice{"b@example.com"}, 1, time.Millisecond
	var err error
	if cfg.Prepared, err = BuildQueued(cfg); err != nil {
		t.Fatal(err)
	}
	if err := SendEmail(t.Context(), svc, cfg, nil); err != nil || requests != 2 {
		t.Errorf("%v after %d requests", err, requests)
	}
}

func TestDirectSend_Verdicts(t *testing.T) {
	for _, tt := range []struct {
		status   int
		reason   string
		want     send.Disposition
		requests int
	}{
		{429, "", send.Overloaded, 1}, // left to the queue
		{403, "userRateLimitExceeded", send.Overloaded, 1},
		{403, "forbidden", send.Refused, 1},
		{400, "", send.Permanent, 1},
		{500, "", send.Temporary, 2}, // repeated as without the queue
	} {
		requests := 0
		svc := fakeGmail(t, func(w http.ResponseWriter, _ *http.Request) {
			requests++
			w.WriteHeader(tt.status)
			_, _ = io.WriteString(w, `{"error":{"message":"refused","errors":[{"reason":"`+tt.reason+`"}]}}`)
		})
		cfg := NewConfig()
		cfg.Mailbox, cfg.To, cfg.MaxRetries, cfg.RetryDelay = "a@example.com", stringSlice{"b@example.com"}, 1, time.Millisecond
		var err error
		if cfg.Prepared, err = BuildQueued(cfg); err != nil {
			t.Fatal(err)
		}
		cfg.QueueTakesOver = true
		err = SendEmail(t.Context(), svc, cfg, nil)
		if err == nil || send.VerdictOf(err).Disposition != tt.want || requests != tt.requests {
			t.Errorf("%d %s: %+v (%v) after %d requests", tt.status, tt.reason, send.VerdictOf(err), err, requests)
		}
	}
}
