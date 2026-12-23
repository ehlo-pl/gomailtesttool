//go:build !integration
// +build !integration

package serve

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func newQueueServer(t *testing.T, limit int) (*Server, *queue.Store, *int) {
	t.Helper()
	store, err := queue.Open(t.Context(), filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	srv, woken := newTestServer(baseSmtpConfig(), nil), 0
	srv.UseQueue(store, limit, func() { woken++ })
	return srv, store, &woken
}

func call(srv *Server, method, path, body, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("X-API-Key", key)
	}
	rr := httptest.NewRecorder()
	srv.handler().ServeHTTP(rr, req)
	return rr
}

const queueRequest = `{"to":["to@example.com"],"bcc":["hidden@example.com"],"subject":"Hi","body":"Secret text"}`

func TestQueue_AcceptAndStatus(t *testing.T) {
	srv, store, woken := newQueueServer(t, 1)
	rr := call(srv, "POST", "/smtp/sendmail", queueRequest, "testkey")
	var got apiResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rr.Code != http.StatusAccepted || got.Status != "queued" || got.ID == "" || *woken != 1 {
		t.Fatalf("%d %s, woken %d", rr.Code, rr.Body, *woken)
	}

	status := call(srv, "GET", "/queue/"+got.ID, "", "testkey")
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"state":"queued"`) ||
		strings.Contains(status.Body.String(), "Secret") {
		t.Fatalf("%d %s", status.Code, status.Body)
	}
	if rr := call(srv, "GET", "/queue", "", "testkey"); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"queued":1`) {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	if rr := call(srv, "GET", "/queue/unknown", "", "testkey"); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown id: %d", rr.Code)
	}
	if rr := call(srv, "POST", "/smtp/sendmail", queueRequest, "testkey"); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("full queue: %d %s", rr.Code, rr.Body)
	}

	m, err := store.Claim(t.Context(), "smtp.example.com:587", time.Minute)
	if err != nil || m == nil {
		t.Fatalf("claim: %v %v", m, err)
	}
	raw := string(m.Raw)
	if len(m.To) != 2 || m.From != "sender@example.com" || !strings.Contains(raw, "Secret text") ||
		!strings.Contains(raw, "Message-ID: <"+m.MessageID+">") || strings.Contains(raw, "hidden@") {
		t.Fatalf("stored message %+v:\n%s", m, raw)
	}
}

func TestQueue_Rejections(t *testing.T) {
	srv, _, _ := newQueueServer(t, 0)
	for _, path := range []string{"/queue", "/queue/x"} {
		if rr := call(srv, "GET", path, "", ""); rr.Code != http.StatusUnauthorized {
			t.Errorf("%s without key: %d", path, rr.Code)
		}
	}
	if rr := call(srv, "POST", "/smtp/sendmail", `{"to":["bad"],"subject":"x"}`, "testkey"); rr.Code != http.StatusBadRequest {
		t.Errorf("invalid recipient: %d", rr.Code)
	}
	off := newTestServer(baseSmtpConfig(), nil)
	if rr := call(off, "GET", "/queue", "", "testkey"); rr.Code != http.StatusServiceUnavailable {
		t.Errorf("queue disabled: %d", rr.Code)
	}
}

func TestQueue_MCP(t *testing.T) {
	srv, store, _ := newQueueServer(t, 0)
	text := func(r *mcp.CallToolResult) string { return r.Content[0].(*mcp.TextContent).Text }

	res, _, err := srv.mcpSMTPSendMail(t.Context(), nil, smtpSendRequest{To: []string{"to@example.com"}, Subject: "x"})
	if err != nil || res.IsError || !strings.Contains(text(res), "queued") {
		t.Fatalf("%+v %v", res, err)
	}
	list, err := store.List(t.Context(), "", 1)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	res, _, _ = srv.mcpQueueStatus(t.Context(), nil, queueStatusRequest{ID: list[0].ID})
	if res.IsError || !strings.Contains(text(res), "queued") {
		t.Fatalf("status: %s", text(res))
	}
	if res, _, _ = srv.mcpQueueStatus(t.Context(), nil, queueStatusRequest{ID: "nope"}); !res.IsError {
		t.Fatal("unknown id is not an error")
	}
}
