package serve

import (
	"encoding/json"
	"net/http"
)

// ewsSendRequest is the JSON body for POST /ews/sendmail and the argument
// schema for the ews_sendmail MCP tool.
//
// There is no from field: EWS sends as the authenticated user. Attachments are
// omitted for the same reason as the Graph endpoint (no server-side file paths
// from remote callers). Bcc is accepted only so a non-empty value can be
// rejected explicitly instead of being silently ignored.
type ewsSendRequest struct {
	To       []string `json:"to"`
	Cc       []string `json:"cc,omitempty"`
	Bcc      []string `json:"bcc,omitempty"` // not supported; non-empty is rejected
	Subject  string   `json:"subject"`
	Body     string   `json:"body,omitempty"`
	BodyHTML string   `json:"bodyHTML,omitempty"` // overrides body when set

	IdempotencyKey string `json:"idempotencyKey,omitempty" jsonschema:"optional: repeating a call with the same key and content does not send the email again"`
}

func (s *Server) handleEWSSendMail(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MB limit

	var req ewsSendRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Message: "invalid JSON: " + err.Error()})
		return
	}

	s.respond(w, r, s.ewsOutgoing(req))
}
