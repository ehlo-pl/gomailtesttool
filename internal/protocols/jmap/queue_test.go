package jmap

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

// fakeJMAP serves discovery, Mailbox/get, Identity/get, uploads and
// submissions. submit gives the response to the import-and-submit request.
type fakeJMAP struct {
	url string

	mu          sync.Mutex
	discoveries int
	uploads     []string
	submissions []string
	status      int    // HTTP status of the API endpoint if not 0
	submit      string // method responses of a submission
}

const submitOK = `["Email/import",{"created":{"imported":{"id":"e1"}}},"c1"],["EmailSubmission/set",{"created":{"submission1":{"id":"s1"}}},"c2"]`

func newFakeJMAP(t *testing.T) *fakeJMAP {
	f := &fakeJMAP{submit: submitOK}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.Contains(r.URL.Path, "well-known"):
			f.discoveries++
			_, _ = io.WriteString(w, `{"capabilities":{"urn:ietf:params:jmap:core":{},"urn:ietf:params:jmap:mail":{},"urn:ietf:params:jmap:submission":{}},
"accounts":{"a1":{"name":"a","isPersonal":true,"accountCapabilities":{}}},"primaryAccounts":{"urn:ietf:params:jmap:mail":"a1","urn:ietf:params:jmap:submission":"a1"},
"username":"a@example.com","apiUrl":"`+f.url+`/api","downloadUrl":"`+f.url+`/d","uploadUrl":"`+f.url+`/up/{accountId}","eventSourceUrl":"`+f.url+`/e","state":"1"}`)
		case strings.HasPrefix(r.URL.Path, "/up/"):
			f.uploads = append(f.uploads, string(body))
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"blobId":"b1"}`)
		case strings.Contains(string(body), "Mailbox/get"):
			_, _ = io.WriteString(w, `{"methodResponses":[["Mailbox/get",{"accountId":"a1","list":[{"id":"dr","name":"Drafts","role":"drafts"},{"id":"se","name":"Sent","role":"sent"}]},"c0"]]}`)
		case strings.Contains(string(body), "Identity/get"):
			_, _ = io.WriteString(w, `{"methodResponses":[["Identity/get",{"accountId":"a1","list":[{"id":"i1","email":"a@example.com"},{"id":"i2","email":"z@example.com"}]},"c0"]]}`)
		case f.status != 0:
			w.WriteHeader(f.status)
		default:
			f.submissions = append(f.submissions, string(body))
			_, _ = io.WriteString(w, `{"methodResponses":[`+f.submit+`]}`)
		}
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func (f *fakeJMAP) config() *Config {
	cfg := NewConfig()
	cfg.Action, cfg.Host, cfg.AllowHTTP = ActionSendMail, f.url, true
	cfg.Username, cfg.Password = "a@example.com", "TopSecretPassword"
	cfg.To, cfg.Bcc = []string{"b@example.com"}, []string{"hidden@example.com"}
	return cfg
}

func deliver(t *testing.T, s send.Sender, cfg *Config) error {
	t.Helper()
	m, err := BuildQueued(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(m.Raw), cfg.Password) {
		t.Fatal("stored message contains the password")
	}
	_, err = s.Send(t.Context(), send.Message{From: m.From, To: m.To, Raw: m.Raw})
	return err
}

func TestQueueSender_ImportsAndReusesSession(t *testing.T) {
	f := newFakeJMAP(t)
	cfg := f.config()
	cfg.SaveToSent = true
	s, err := NewQueueSender(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := deliver(t, s, cfg); err != nil {
			t.Fatal(err)
		}
	}
	if f.discoveries != 1 || len(f.uploads) != 2 {
		t.Fatalf("%d discoveries, %d uploads", f.discoveries, len(f.uploads))
	}
	if !strings.Contains(f.uploads[0], "Message-ID: <") || strings.Contains(f.uploads[0], "hidden@") {
		t.Errorf("message: %s", f.uploads[0])
	}
	if req := f.submissions[0]; !json.Valid([]byte(req)) || !strings.Contains(req, "hidden@example.com") || !strings.Contains(req, `"se"`) || !strings.Contains(req, `"i1"`) {
		t.Errorf("submission: %s", req)
	}
}

func TestQueueSender_Verdicts(t *testing.T) {
	refused := func(kind string) string {
		return `["Email/import",{"created":{"imported":{"id":"e1"}}},"c1"],["EmailSubmission/set",{"notCreated":{"submission1":{"type":"` + kind + `"}}},"c2"]`
	}
	tests := []struct {
		name   string
		change func(*fakeJMAP, *Config)
		want   send.Disposition
	}{
		{"recipient refused", func(f *fakeJMAP, _ *Config) { f.submit = refused("invalidRecipients") }, send.Permanent},
		{"rate limit", func(f *fakeJMAP, _ *Config) { f.submit = refused("rateLimit") }, send.Overloaded},
		{"method error", func(f *fakeJMAP, _ *Config) { f.submit = `["error",{"type":"serverUnavailable"},"c1"]` }, send.Overloaded},
		{"server trouble", func(f *fakeJMAP, _ *Config) { f.submit = `["error",{"type":"serverFail"},"c1"]` }, send.Temporary},
		{"login refused", func(f *fakeJMAP, _ *Config) { f.status = 401 }, send.Refused},
		{"no identity for sender", func(_ *fakeJMAP, c *Config) { c.From = "stranger@example.net" }, send.Permanent},
	}
	for _, tt := range tests {
		f := newFakeJMAP(t)
		cfg := f.config()
		s, err := NewQueueSender(cfg)
		if err != nil {
			t.Fatal(err)
		}
		tt.change(f, cfg)
		if err := deliver(t, s, cfg); err == nil || send.VerdictOf(err).Disposition != tt.want {
			t.Errorf("%s: %+v (%v), want %v", tt.name, send.VerdictOf(err), err, tt.want)
		}
	}
}

func TestDirectSend_Verdicts(t *testing.T) {
	tests := []struct {
		name   string
		change func(*fakeJMAP)
		want   send.Disposition
	}{
		{"rate limit", func(f *fakeJMAP) { f.submit = `["error",{"type":"rateLimit"},"c1"]` }, send.Overloaded},
		{"unavailable", func(f *fakeJMAP) { f.status = 503 }, send.Overloaded},
		{"login refused", func(f *fakeJMAP) { f.status = 401 }, send.Refused},
		{"recipient refused", func(f *fakeJMAP) {
			f.submit = `["Email/set",{"created":{"draft":{"id":"e"}}},"c1"],["EmailSubmission/set",{"notCreated":{"submission1":{"type":"invalidRecipients"}}},"c2"]`
		}, send.Permanent},
	}
	for _, tt := range tests {
		f := newFakeJMAP(t)
		tt.change(f)
		if err := sendMail(t.Context(), f.config(), nil, nil); err == nil || send.VerdictOf(err).Disposition != tt.want {
			t.Errorf("%s: %+v (%v), want %v", tt.name, send.VerdictOf(err), err, tt.want)
		}
	}
	cfg := newFakeJMAP(t).config()
	cfg.Host = "http://127.0.0.1:1"
	if err := sendMail(t.Context(), cfg, nil, nil); send.VerdictOf(err).Disposition != send.Unreachable {
		t.Errorf("no server: %+v (%v)", send.VerdictOf(err), err)
	}
}
