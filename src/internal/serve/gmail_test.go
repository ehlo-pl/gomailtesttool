//go:build !integration
// +build !integration

package serve

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"google.golang.org/api/option"
	gmailapi "google.golang.org/api/gmail/v1"

	"github.com/ehlo-pl/gomailtesttool/internal/protocols/gmail"
)

// baseGmailConfig returns a minimal gmail.Config (bearer-token auth) that
// passes startup validation without contacting Google.
func baseGmailConfig() *gmail.Config {
	cfg := gmail.NewConfig()
	cfg.BearerToken = "test-token"
	cfg.Mailbox = "sender@example.com"
	cfg.Action = gmail.ActionSendMail
	cfg.MaxRetries = 0
	return cfg
}

// fakeGmail starts a server standing in for the Gmail API. It answers
// messages.send with a message id and returns a func giving the decoded raw
// RFC 5322 message from the last send.
func fakeGmail(t *testing.T) (*Server, func() string) {
	t.Helper()
	var mu sync.Mutex
	var lastRaw string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/users/me/messages/send") {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		var msg struct {
			Raw string `json:"raw"`
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &msg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		raw, err := base64.URLEncoding.DecodeString(msg.Raw)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		lastRaw = string(raw)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg-123"}`)
	}))
	t.Cleanup(ts.Close)

	svc, err := gmailapi.NewService(context.Background(),
		option.WithEndpoint(ts.URL+"/"),
		option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("create gmail service: %v", err)
	}

	cfg := baseGmailConfig()
	// Content set on the base (as if from GMAIL* env vars) must not leak into
	// API-sent messages.
	cfg.Headers = []string{"X-Leak: yes"}
	cfg.AttachmentFiles = []string{"/etc/passwd"}

	srv := newTestServer(nil, nil)
	srv.gmailBase = cfg
	srv.gmailSvc = svc
	return srv, func() string {
		mu.Lock()
		defer mu.Unlock()
		return lastRaw
	}
}

func TestHandleGmailSendMail_NilBase_Returns503(t *testing.T) {
	srv := newTestServer(nil, nil)
	rr := serve(t, srv, http.MethodPost, "/gmail/sendmail",
		map[string]any{"to": []string{"a@b.com"}, "subject": "hi"}, "testkey")
	if rr.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rr.Code)
	}
}

func TestHandleGmailSendMail_Validation(t *testing.T) {
	tests := []struct {
		name    string
		body    map[string]any
		wantMsg string
	}{
		{"No recipients", map[string]any{"subject": "hi"}, "at least one recipient"},
		{"Missing subject", map[string]any{"to": []string{"a@b.com"}}, "subject is required"},
		{"Invalid bcc", map[string]any{"bcc": []string{"bad"}, "subject": "hi"}, "invalid recipient address"},
		{"Invalid priority", map[string]any{"to": []string{"a@b.com"}, "subject": "hi", "priority": "urgent"}, "invalid priority"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTestServer(nil, nil)
			srv.gmailBase = baseGmailConfig()
			rr := serve(t, srv, http.MethodPost, "/gmail/sendmail", tt.body, "testkey")
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", rr.Code, rr.Body.String())
			}
			if resp := decodeResp(t, rr); !strings.Contains(resp.Message, tt.wantMsg) {
				t.Errorf("message = %q, want it to contain %q", resp.Message, tt.wantMsg)
			}
		})
	}
}

func TestHandleGmailSendMail_ValidRequest_NilService_Returns503(t *testing.T) {
	srv := newTestServer(nil, nil)
	srv.gmailBase = baseGmailConfig() // gmailSvc stays nil
	rr := serve(t, srv, http.MethodPost, "/gmail/sendmail",
		map[string]any{"to": []string{"a@b.com"}, "subject": "hi"}, "testkey")
	if rr.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rr.Code)
	}
}

func TestHandleGmailSendMail_SendsRawMessage(t *testing.T) {
	srv, lastRaw := fakeGmail(t)
	rr := serve(t, srv, http.MethodPost, "/gmail/sendmail", map[string]any{
		"to":       []string{"bob@example.com"},
		"bcc":      []string{"audit@example.com"},
		"subject":  "Hello Gmail",
		"body":     "plain body",
		"priority": "high",
	}, "testkey")

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rr.Code, rr.Body.String())
	}
	raw := lastRaw()
	for _, want := range []string{
		"From: sender@example.com",
		"To: bob@example.com",
		"Bcc: audit@example.com", // Gmail derives recipients from headers
		"Subject: Hello Gmail",
		"X-Priority: 1",
		"plain body",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("raw message missing %q:\n%s", want, raw)
		}
	}
	for _, leak := range []string{"X-Leak", "Content-Disposition: attachment"} {
		if strings.Contains(raw, leak) {
			t.Errorf("raw message contains base-config content %q; request content must replace it", leak)
		}
	}
}

func TestMCPGmailSendMail_Sends(t *testing.T) {
	srv, lastRaw := fakeGmail(t)
	res, _, err := srv.mcpGmailSendMail(context.Background(), nil, gmailSendRequest{
		Cc:       []string{"carol@example.com"},
		Subject:  "via mcp",
		BodyHTML: "<p>hi</p>",
	})
	if err != nil {
		t.Fatalf("unexpected protocol error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %s", toolResultText(t, res))
	}
	raw := lastRaw()
	if !strings.Contains(raw, "Cc: carol@example.com") || !strings.Contains(raw, "text/html") {
		t.Errorf("expected Cc header and HTML part in raw message:\n%s", raw)
	}
}

func TestMCPGmailSendMail_UnconfiguredBackend(t *testing.T) {
	srv := newTestServer(nil, nil)
	res, _, err := srv.mcpGmailSendMail(context.Background(), nil,
		gmailSendRequest{To: []string{"a@b.com"}, Subject: "hi"})
	if err != nil {
		t.Fatalf("unexpected protocol error: %v", err)
	}
	if !res.IsError {
		t.Error("expected IsError result for unconfigured Gmail backend")
	}
	if msg := toolResultText(t, res); !strings.Contains(msg, "Gmail not configured") {
		t.Errorf("message %q should mention Gmail not configured", msg)
	}
}

func TestMCPListBackends_Gmail(t *testing.T) {
	srv, _ := fakeGmail(t)
	res, _, err := srv.mcpListBackends(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if msg := toolResultText(t, res); !strings.Contains(msg, "gmail_sendmail: available") {
		t.Errorf("message %q should report gmail_sendmail available", msg)
	}
}
