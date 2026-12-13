//go:build !integration
// +build !integration

package serve

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const fakeCreateItemSuccess = `<?xml version="1.0" encoding="utf-8"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/">
  <s:Body>
    <m:CreateItemResponse xmlns:m="http://schemas.microsoft.com/exchange/services/2006/messages">
      <m:ResponseMessages>
        <m:CreateItemResponseMessage ResponseClass="Success">
          <m:ResponseCode>NoError</m:ResponseCode>
        </m:CreateItemResponseMessage>
      </m:ResponseMessages>
    </m:CreateItemResponse>
  </s:Body>
</s:Envelope>`

// fakeEWS starts a TLS server answering every EWS request with a successful
// CreateItem response, and returns an EWS base config pointing at it plus a
// func returning the last SOAP request body received.
func fakeEWS(t *testing.T) (*Server, func() string) {
	t.Helper()
	var mu sync.Mutex
	var last string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		last = string(b)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/xml; charset=utf-8")
		_, _ = io.WriteString(w, fakeCreateItemSuccess)
	}))
	t.Cleanup(ts.Close)

	host, portStr, err := net.SplitHostPort(strings.TrimPrefix(ts.URL, "https://"))
	if err != nil {
		t.Fatalf("parse test server URL: %v", err)
	}
	port, _ := strconv.Atoi(portStr)

	cfg := baseEWSConfig()
	cfg.Host = host
	cfg.Port = port
	cfg.SkipVerify = true
	cfg.AuthMethod = "Basic"
	// Content set on the base (as if from EWS* env vars) must not leak into
	// API-sent messages.
	cfg.AttachmentFiles = []string{"/etc/passwd"}
	cfg.Headers = []string{"X-Leak: yes"}

	srv := newTestServer(nil, nil)
	srv.ewsBase = cfg
	return srv, func() string {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
}

func TestHandleEWSSendMail_SendsViaCreateItem(t *testing.T) {
	srv, lastBody := fakeEWS(t)
	rr := serve(t, srv, http.MethodPost, "/ews/sendmail", map[string]any{
		"to":      []string{"bob@example.com"},
		"cc":      []string{"carol@example.com"},
		"subject": "Hello <EWS>",
		"body":    "plain body",
	}, "testkey")

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rr.Code, rr.Body.String())
	}
	soap := lastBody()
	for _, want := range []string{
		`MessageDisposition="SendOnly"`,
		"bob@example.com",
		"carol@example.com",
		"Hello &lt;EWS&gt;",
		`BodyType="Text"`,
		"plain body",
	} {
		if !strings.Contains(soap, want) {
			t.Errorf("SOAP request missing %q:\n%s", want, soap)
		}
	}
	for _, leak := range []string{"X-Leak", "FileAttachment"} {
		if strings.Contains(soap, leak) {
			t.Errorf("SOAP request contains base-config content %q; request content must replace it", leak)
		}
	}
}

func TestMCPEWSSendMail_Sends(t *testing.T) {
	srv, lastBody := fakeEWS(t)
	res, _, err := srv.mcpEWSSendMail(context.Background(), nil, ewsSendRequest{
		To:       []string{"bob@example.com"},
		Subject:  "via mcp",
		BodyHTML: "<p>hi</p>",
	})
	if err != nil {
		t.Fatalf("unexpected protocol error: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %s", toolResultText(t, res))
	}
	if soap := lastBody(); !strings.Contains(soap, `BodyType="HTML"`) {
		t.Errorf("expected HTML body in SOAP request:\n%s", soap)
	}
}

func TestMCPEWSSendMail_UnconfiguredBackend(t *testing.T) {
	srv := newTestServer(nil, nil)
	res, _, err := srv.mcpEWSSendMail(context.Background(), nil,
		ewsSendRequest{To: []string{"a@b.com"}, Subject: "hi"})
	if err != nil {
		t.Fatalf("unexpected protocol error: %v", err)
	}
	if !res.IsError {
		t.Error("expected IsError result for unconfigured EWS backend")
	}
	if msg := toolResultText(t, res); !strings.Contains(msg, "EWS not configured") {
		t.Errorf("message %q should mention EWS not configured", msg)
	}
}

func TestMCPListBackends_EWS(t *testing.T) {
	srv := newTestServer(nil, nil)
	srv.ewsBase = baseEWSConfig()
	res, _, err := srv.mcpListBackends(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if msg := toolResultText(t, res); !strings.Contains(msg, "ews_sendmail: available") {
		t.Errorf("message %q should report ews_sendmail available", msg)
	}
}
