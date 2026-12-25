//go:build !integration
// +build !integration

package msgraph

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/kiota-abstractions-go/authentication"
	msgraphsdk "github.com/microsoftgraph/msgraph-sdk-go"
)

// newFakeGraph returns a client whose requests are answered by handler.
func newFakeGraph(t *testing.T, handler http.HandlerFunc) *msgraphsdk.GraphServiceClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	adapter, err := msgraphsdk.NewGraphRequestAdapter(&authentication.AnonymousAuthenticationProvider{})
	if err != nil {
		t.Fatal(err)
	}
	client := msgraphsdk.NewGraphServiceClient(adapter)
	adapter.SetBaseUrl(srv.URL + "/v1.0")
	return client
}

// writeGraphError answers with an OData error.
func writeGraphError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":{"code":"` + code + `","message":"refused"}}`))
}

// A refusal by Graph must not be reported as a sent message.
func TestSendEmail_ReportsHTTPErrors(t *testing.T) {
	eml := filepath.Join(t.TempDir(), "m.eml")
	if err := os.WriteFile(eml, []byte("To: b@example.com\r\nSubject: x\r\n\r\nbody"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, mimeFile := range map[string]string{"json": "", "mime": eml} {
		client := newFakeGraph(t, func(w http.ResponseWriter, _ *http.Request) { writeGraphError(w, 403, "ErrorAccessDenied") })
		cfg := NewConfig()
		cfg.MIMEBase64 = mimeFile
		err := SendEmail(t.Context(), client, "a@example.com", []string{"b@example.com"}, nil, nil, "s", "b", "", nil, cfg, nil)
		if err == nil {
			t.Errorf("%s: HTTP 403 was reported as success", name)
		}
	}
}
