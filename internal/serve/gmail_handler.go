package serve

import (
	"encoding/json"
	"net/http"
)

// gmailSendRequest is the JSON body for POST /gmail/sendmail and the argument
// schema for the gmail_sendmail MCP tool.
//
// There is no from field: Gmail sends as the configured mailbox (the
// domain-wide delegation subject, or the bearer token's user). Attachments are
// omitted for the same reason as the Graph endpoint (no server-side file paths
// from remote callers).
type gmailSendRequest struct {
	// To uses omitempty so the inferred MCP input schema does not mark it
	// required: a cc/bcc-only send is valid (enforced in sendGmail).
	To       []string `json:"to,omitempty"`
	Cc       []string `json:"cc,omitempty"`
	Bcc      []string `json:"bcc,omitempty"`
	Subject  string   `json:"subject"`
	Body     string   `json:"body,omitempty"`
	BodyHTML string   `json:"bodyHTML,omitempty"` // sent alongside body as multipart/alternative when both are set
	Priority string   `json:"priority,omitempty"` // high, normal, low (default: normal)
}

func (s *Server) handleGmailSendMail(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MB limit

	var req gmailSendRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Message: "invalid JSON: " + err.Error()})
		return
	}

	csvLogger := newServeCSVLogger(s.logger, "gmail-sendmail")
	if csvLogger != nil {
		defer func() { _ = csvLogger.Close() }()
	}

	if se := s.sendGmail(r.Context(), req, csvLogger); se != nil {
		writeSendError(w, se)
		return
	}

	writeJSON(w, http.StatusOK, apiResponse{Status: "ok"})
}
