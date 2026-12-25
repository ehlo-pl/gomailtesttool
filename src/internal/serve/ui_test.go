package serve

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ehlo-pl/gomailtesttool/internal/webui"
)

func TestUIDataNeedsTheAPIKey(t *testing.T) {
	ui, err := webui.New(webui.Options{})
	if err != nil {
		t.Fatal(err)
	}
	srv := newTestServer(nil, nil)
	get := func(method, path, key string) int {
		r := httptest.NewRequest(method, path, nil)
		if key != "" {
			r.Header.Set("X-API-Key", key)
		}
		w := httptest.NewRecorder()
		srv.handler().ServeHTTP(w, r)
		return w.Code
	}
	if code := get("GET", "/ui/", "testkey"); code == http.StatusOK && srv.ui == nil {
		// GET / answers every path that has no other route.
		t.Log("without the web interface /ui/ shows the summary")
	}
	if code := get("GET", "/ui/", ""); code != http.StatusUnauthorized {
		t.Errorf("without the web interface: GET /ui/ = %d, want 401", code)
	}

	srv.UseUI(ui)
	for _, c := range []struct {
		method, path, key string
		want              int
	}{
		{"GET", "/ui/", "", 200},
		{"GET", "/ui/app.js", "", 200},
		{"GET", "/ui", "", 302},
		{"GET", "/ui/api/actions", "", 401},
		{"GET", "/ui/api/actions", "wrong", 401},
		{"GET", "/ui/api/actions", "testkey", 200},
		{"POST", "/ui/api/run", "", 401},
		{"POST", "/ui/", "", 401},
		{"GET", "/ui/../queue", "", 401},
		{"GET", "/queue", "", 401},
	} {
		if code := get(c.method, c.path, c.key); code != c.want {
			t.Errorf("%s %s with key %q = %d, want %d", c.method, c.path, c.key, code, c.want)
		}
	}
}

func TestCheckUI(t *testing.T) {
	for _, c := range []struct {
		listen      string
		ui, actions bool
		ok          bool
	}{
		{"0.0.0.0", true, false, true},
		{"127.0.0.1", true, true, true},
		{"::1", true, true, true},
		{"localhost", true, true, true},
		{"0.0.0.0", true, true, false},
		{"", true, true, false},
		{"192.0.2.1", true, true, false},
		{"127.0.0.1", false, true, false},
	} {
		err := checkUI(&Config{Listen: c.listen, EnableUI: c.ui, UIActions: c.actions})
		if (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestSectionSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("smtp:\n  host: mail.example.com\n  port: 25\n  starttls: true\n  header: [\"X-A: 1\", \"X-B: 2\"]\nimap:\n  host: other.example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := sectionSettings(path, "smtp")
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"host": "mail.example.com", "port": "25", "starttls": "true", "header": "X-A: 1,X-B: 2"} {
		if got[key] != want {
			t.Errorf("%s = %q, want %q", key, got[key], want)
		}
	}
	if got, err := sectionSettings("", "smtp"); err != nil || len(got) != 0 {
		t.Errorf("without a file: %v, %v", got, err)
	}
}
