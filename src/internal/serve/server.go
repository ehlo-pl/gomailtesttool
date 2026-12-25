package serve

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/version"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/ews"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/gmail"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/msgraph"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/smtp"
	"github.com/ehlo-pl/gomailtesttool/internal/webui"
	msgraphsdk "github.com/microsoftgraph/msgraph-sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	gmailapi "google.golang.org/api/gmail/v1"
)

// Server holds shared state for the HTTP serve command.
type Server struct {
	config      *Config
	smtpBase    *smtp.Config                   // nil when SMTP env vars are absent
	msgraphBase *msgraph.Config                // nil when MSGRAPH env vars are absent
	graphClient *msgraphsdk.GraphServiceClient // nil when msgraphBase is nil
	ewsBase     *ews.Config                    // nil when EWS env vars are absent
	gmailBase   *gmail.Config                  // nil when GMAIL env vars are absent
	gmailSvc    *gmailapi.Service              // nil when gmailBase is nil
	logger      *slog.Logger
	queue       *QueueOptions // nil unless UseQueue was called: messages are then sent at once
	queueBroken bool          // the queue should be there but could not be opened
	ui          *webui.UI     // nil unless UseUI was called
}

// New creates a Server. smtpBase, msgraphBase, ewsBase and gmailBase may be nil
// when the corresponding credentials were not configured at startup.
func New(cfg *Config, smtpBase *smtp.Config, msgraphBase *msgraph.Config, graphClient *msgraphsdk.GraphServiceClient, ewsBase *ews.Config, gmailBase *gmail.Config, gmailSvc *gmailapi.Service, logger *slog.Logger) *Server {
	return &Server{
		config:      cfg,
		smtpBase:    smtpBase,
		msgraphBase: msgraphBase,
		graphClient: graphClient,
		ewsBase:     ewsBase,
		gmailBase:   gmailBase,
		gmailSvc:    gmailSvc,
		logger:      logger,
	}
}

// UseUI adds the web interface. Call it before Run.
func (s *Server) UseUI(ui *webui.UI) { s.ui = ui }

// Run starts the HTTP server and blocks until ctx is cancelled or the server errors.
func (s *Server) Run(ctx context.Context) error {
	addr := net.JoinHostPort(s.config.Listen, strconv.Itoa(s.config.Port))
	srv := &http.Server{
		Addr:         addr,
		Handler:      s.handler(),
		ReadTimeout:  5 * time.Second,
		WriteTimeout: smtpSendTimeout + 10*time.Second, // the longest handler, and time for the response
		IdleTimeout:  60 * time.Second,                 // keep-alive connections closed after 60s of inactivity
	}

	s.logger.Info("HTTP server listening", "addr", addr)

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		s.logger.Info("Shutting down HTTP server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

// handler builds the fully-wrapped HTTP handler: the route mux behind the
// API-key middleware. It is separated from Run so tests can exercise route
// registration (http.ServeMux panics on conflicting patterns) without binding a
// socket.
func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleSummary)
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("POST /smtp/sendmail", s.handleSMTPSendMail)
	mux.HandleFunc("POST /msgraph/sendmail", s.handleMsgraphSendMail)
	mux.HandleFunc("POST /ews/sendmail", s.handleEWSSendMail)
	mux.HandleFunc("POST /gmail/sendmail", s.handleGmailSendMail)
	mux.HandleFunc("GET /queue", s.handleQueueStatus)
	mux.HandleFunc("GET /queue/{id}", s.handleQueuedMessage)

	// Mount the MCP server over Streamable HTTP alongside the REST API. The
	// methods are registered explicitly (POST send, GET SSE stream, DELETE
	// session end) so the patterns are more specific than "GET /" and do not
	// conflict with it. A fresh mcp.Server is built per session; the handler is
	// wrapped by apiKeyMiddleware like every other route, so /mcp requires
	// X-API-Key too (MCP must not be an auth bypass).
	if s.config.EnableMCP {
		mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
			return s.newMCPServer()
		}, nil)
		mux.Handle("POST /mcp", mcpHandler)
		mux.Handle("GET /mcp", mcpHandler)
		mux.Handle("DELETE /mcp", mcpHandler)
	}

	if s.ui != nil {
		s.ui.Register(mux)
	}

	return s.apiKeyMiddleware(mux)
}

// apiKeyMiddleware enforces X-API-Key on all routes except /health, GET / and
// the static files of the web interface.
func (s *Server) apiKeyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exempt := r.URL.Path == "/health" || (r.URL.Path == "/" && r.Method == http.MethodGet) ||
			(s.ui != nil && webui.IsPublic(r))
		provided := r.Header.Get("X-API-Key")
		// Fail closed: an empty configured key must never authenticate a request,
		// even one sent without an X-API-Key header.
		if !exempt && (s.config.APIKey == "" || provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(s.config.APIKey)) != 1) {
			writeJSON(w, http.StatusUnauthorized, apiResponse{Status: "error", Message: "missing or invalid X-API-Key"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	health := map[string]string{"status": "ok", "version": version.Get()}
	// One word only: this endpoint needs no API key.
	if s.queue != nil {
		health["queue"] = s.queueHealth(r.Context())
	} else if s.queueBroken {
		health["queue"] = "stalled"
	}
	writeJSON(w, http.StatusOK, health)
}

func (s *Server) handleSummary(w http.ResponseWriter, r *http.Request) {
	type endpointInfo struct {
		Method      string `json:"method"`
		Path        string `json:"path"`
		Description string `json:"description"`
		Available   bool   `json:"available"`
	}
	type summaryResponse struct {
		Name      string         `json:"name"`
		Version   string         `json:"version"`
		Endpoints []endpointInfo `json:"endpoints"`
	}
	writeJSON(w, http.StatusOK, summaryResponse{
		Name:    "gomailtest serve",
		Version: version.Get(),
		Endpoints: []endpointInfo{
			{Method: "GET", Path: "/health", Description: "Health check (no API key required)", Available: true},
			{Method: "POST", Path: "/smtp/sendmail", Description: "Send email via SMTP (X-API-Key required)", Available: s.smtpBase != nil},
			{Method: "POST", Path: "/msgraph/sendmail", Description: "Send email via Microsoft Graph (X-API-Key required)", Available: s.msgraphBase != nil && s.graphClient != nil},
			{Method: "POST", Path: "/ews/sendmail", Description: "Send email via EWS (X-API-Key required)", Available: s.ewsBase != nil},
			{Method: "POST", Path: "/gmail/sendmail", Description: "Send email via the Gmail API (X-API-Key required)", Available: s.gmailBase != nil && s.gmailSvc != nil},
			{Method: "GET", Path: "/queue", Description: "Queue totals; /queue/{id} shows one message (X-API-Key required)", Available: s.queue != nil},
			{Method: "POST", Path: "/mcp", Description: "MCP (Streamable HTTP) endpoint exposing the sendmail tools (X-API-Key required)", Available: s.config.EnableMCP},
			{Method: "GET", Path: "/ui/", Description: "Web interface (asks for the API key)", Available: s.ui != nil},
		},
	})
}

// writeSendError maps a classified send error to its HTTP status code and the
// standard JSON envelope.
func writeSendError(w http.ResponseWriter, se *sendError) {
	var code int
	switch se.kind {
	case sendErrBadRequest:
		code = http.StatusBadRequest
	case sendErrUnavailable:
		code = http.StatusServiceUnavailable
	case sendErrConflict:
		code = http.StatusUnprocessableEntity
	default:
		code = http.StatusInternalServerError
	}
	writeJSON(w, code, apiResponse{Status: "error", Message: se.msg, ID: se.id})
}

// newServeCSVLogger creates a per-request CSV result logger for the serve mode,
// logging a warning and returning nil (rather than failing the request) if it
// cannot be initialised. Callers must close a non-nil logger.
func newServeCSVLogger(slogger *slog.Logger, action string) logger.Logger {
	l, err := logger.NewLogger(logger.LogFormatCSV, "servetool", action)
	if err != nil {
		slogger.Warn("Could not initialise CSV logger", "action", action, "error", err)
		return nil
	}
	return l
}

// apiResponse is the standard JSON envelope for all endpoint responses.
type apiResponse struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	ID      string `json:"id,omitempty"`     // queue ID of a stored message
	Reason  string `json:"reason,omitempty"` // why a queued message was not sent at once
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
