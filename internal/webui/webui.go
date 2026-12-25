// Package webui is the web interface of "gomailtest serve": static pages and,
// if enabled, an API that runs protocol actions.
package webui

import (
	"context"
	"embed"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

//go:embed static
var static embed.FS

// pages maps the public paths to their files and content types. They hold no
// secrets, so they can be read without the API key; everything else needs it.
var pages = map[string]struct{ file, contentType string }{
	"/ui/":          {"static/index.html", "text/html; charset=utf-8"},
	"/ui/app.js":    {"static/app.js", "text/javascript; charset=utf-8"},
	"/ui/style.css": {"static/style.css", "text/css; charset=utf-8"},
}

// IsPublic tells whether a request only reads a static page.
func IsPublic(r *http.Request) bool {
	_, ok := pages[r.URL.Path]
	return r.Method == http.MethodGet && (ok || r.URL.Path == "/ui")
}

// Options configure the web interface.
type Options struct {
	// Actions enables running protocol actions. Without it only the pages for
	// sending and for the queue work.
	Actions bool
	// Root is the command tree the actions are taken from.
	Root *cobra.Command
	// Exe is the program that runs the actions; empty means this one.
	Exe string
	// Defaults returns the server's settings for a protocol, by flag name. An
	// environment variable of the server takes precedence over them.
	Defaults func(protocol string) (map[string]string, error)
	// Overrides are settings, by flag name, that take precedence over the
	// environment of the server.
	Overrides map[string]string
	// Context ends when the server stops; running actions are stopped then.
	Context context.Context
	Logger  *slog.Logger
}

// UI serves the web interface.
type UI struct {
	enabled   bool
	protocols []*protocol
	runner    *runner
}

// New creates the web interface.
func New(o Options) (*UI, error) {
	ui := &UI{enabled: o.Actions}
	if !o.Actions {
		return ui, nil
	}
	if o.Exe == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		o.Exe = exe
	}
	if o.Context == nil {
		o.Context = context.Background()
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	protocols, err := catalogue(o, os.Environ())
	if err != nil {
		return nil, err
	}
	ui.protocols = protocols
	ui.runner = newRunner(o)
	return ui, nil
}

// Register adds the routes to mux. The caller must require the API key for
// every request that is not IsPublic.
func (ui *UI) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /ui", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/ui/", http.StatusFound)
	})
	for path, page := range pages {
		pattern := "GET " + path
		if strings.HasSuffix(path, "/") {
			pattern += "{$}"
		}
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			data, err := static.ReadFile(page.file)
			if err != nil {
				http.Error(w, "page not found", http.StatusNotFound)
				return
			}
			setHeaders(w)
			w.Header().Set("Content-Type", page.contentType)
			_, _ = w.Write(data)
		})
	}
	mux.HandleFunc("GET /ui/api/actions", ui.handleActions)
	mux.HandleFunc("POST /ui/api/run", ui.handleRun)
}

// setHeaders allows the page to load only its own files and talk only to its
// own server, and other sites not to embed it.
func setHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-cache")
}

func (ui *UI) handleActions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"enabled": ui.enabled, "protocols": ui.protocols})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"status": "error", "message": message})
}
