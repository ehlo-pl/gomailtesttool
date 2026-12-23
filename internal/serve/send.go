package serve

import (
	"context"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/validation"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/ews"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/gmail"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/msgraph"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/smtp"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
)

// sendErrKind classifies a send failure so each transport (HTTP REST, MCP) can
// map it to its own status model: HTTP maps to 400/503/500, MCP to an error
// tool result.
type sendErrKind int

const (
	sendErrBadRequest  sendErrKind = iota // invalid input (HTTP 400)
	sendErrUnavailable                    // backend not configured (HTTP 503)
	sendErrInternal                       // send failed (HTTP 500)
	sendErrConflict                       // idempotency key used for another message (HTTP 422)
)

// sendError is the classified error returned by the transport-agnostic send core.
// msg is the user-facing message; it mirrors the strings the HTTP API returned
// before the transport split, so behavior is unchanged for REST clients.
type sendError struct {
	kind  sendErrKind
	msg   string
	id    string // queue ID of the message, if there is one
	cause error  // why the send failed; not shown to clients
}

func (e *sendError) Error() string { return e.msg }

func badRequest(msg string) *sendError  { return &sendError{kind: sendErrBadRequest, msg: msg} }
func unavailable(msg string) *sendError { return &sendError{kind: sendErrUnavailable, msg: msg} }
func internalError(msg string) *sendError {
	return &sendError{kind: sendErrInternal, msg: msg}
}

// sanitizeEmailSubjectInput strips CR/LF from a subject to prevent header
// injection before it reaches the SMTP layer.
func sanitizeEmailSubjectInput(subject string) string {
	subject = strings.ReplaceAll(subject, "\r", "")
	subject = strings.ReplaceAll(subject, "\n", "")
	return strings.TrimSpace(subject)
}

// sanitizeEmailBodyInput normalises line endings and drops control characters
// (other than newline/tab) from a message body.
func sanitizeEmailBodyInput(body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")

	var b strings.Builder
	b.Grow(len(body))
	for _, r := range body {
		if r == '\n' || r == '\t' || r >= 0x20 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// prepareSMTP validates req and overlays it on the server's SMTP base config.
func (s *Server) prepareSMTP(req smtpSendRequest) (*smtp.Config, *sendError) {
	if s.smtpBase == nil {
		return nil, unavailable("SMTP not configured (set SMTPHOST and related env vars)")
	}

	if len(req.To) == 0 {
		return nil, badRequest("to is required")
	}
	if req.Subject == "" {
		return nil, badRequest("subject is required")
	}
	if req.From == "" && s.smtpBase.From == "" {
		return nil, badRequest("from is required (set SMTPFROM or provide 'from' in request body)")
	}
	if req.From != "" {
		if err := validation.ValidateEmail(req.From); err != nil {
			return nil, badRequest("invalid from address: " + err.Error())
		}
	}
	for _, addr := range req.To {
		if err := validation.ValidateEmail(addr); err != nil {
			return nil, badRequest("invalid to address " + addr + ": " + err.Error())
		}
	}
	for _, addr := range req.Cc {
		if err := validation.ValidateEmail(addr); err != nil {
			return nil, badRequest("invalid cc address " + addr + ": " + err.Error())
		}
	}
	for _, addr := range req.Bcc {
		if err := validation.ValidateEmail(addr); err != nil {
			return nil, badRequest("invalid bcc address " + addr + ": " + err.Error())
		}
	}
	if req.Priority != "" && !validPriority(req.Priority) {
		return nil, badRequest("invalid priority: " + req.Priority + " (must be one of: high, normal, low)")
	}

	// Clone base config and overlay request content. As for the other backends,
	// content set in the server's SMTP* variables must not leak into every
	// message.
	cfg := *s.smtpBase
	cfg.To = req.To
	cfg.Cc = req.Cc
	cfg.Bcc = req.Bcc
	cfg.Subject = sanitizeEmailSubjectInput(req.Subject)
	cfg.Body = sanitizeEmailBodyInput(req.Body)
	cfg.BodyHTML = ""
	cfg.Priority = "normal"
	cfg.Template = ""
	cfg.TemplateVars = nil
	cfg.RawMessage = nil
	cfg.RawMessageID = ""
	cfg.Attachments = nil
	cfg.InlineAttachments = nil
	cfg.Headers = nil
	cfg.MessageID = ""
	cfg.Action = smtp.ActionSendMail
	if req.From != "" {
		cfg.From = req.From
	}
	if req.Priority != "" {
		cfg.Priority = strings.ToLower(req.Priority)
	}
	return &cfg, nil
}

// smtpSendTimeout limits a direct SMTP send. A server may scan the content for
// minutes before it confirms the message; giving up earlier would report an
// accepted message as failed. It is as long as the limit of the queue workers.
const smtpSendTimeout = 5 * time.Minute

// sendSMTP validates req against the server's SMTP base config and sends the
// message. It is transport-agnostic — both the REST handler and the MCP tool
// call it. csvLogger may be nil (e.g. stdio MCP mode), in which case no result
// row is written; the underlying SendMail tolerates a nil logger.
func (s *Server) sendSMTP(ctx context.Context, req smtpSendRequest, prepared *queue.Message, csvLogger logger.Logger) *sendError {
	cfg, se := s.prepareSMTP(req)
	if se != nil {
		return se
	}
	cfg.Prepared = prepared // nil: build it from cfg

	sendCtx, cancel := context.WithTimeout(ctx, smtpSendTimeout)
	defer cancel()

	if err := smtp.SendMail(sendCtx, cfg, csvLogger, s.logger); err != nil {
		s.logger.Error("SMTP sendmail failed", "error", err)
		return &sendError{kind: sendErrInternal, msg: "send failed", cause: err}
	}
	return nil
}

// prepareMsgraph validates req and overlays it on the server's base config.
func (s *Server) prepareMsgraph(req msgraphSendRequest) (*msgraph.Config, *sendError) {
	if s.msgraphBase == nil {
		return nil, unavailable("Microsoft Graph not configured (set MSGRAPHTENANTID, MSGRAPHCLIENTID and auth env vars)")
	}

	if len(req.To) == 0 && len(req.Cc) == 0 && len(req.Bcc) == 0 {
		return nil, badRequest("at least one recipient is required (to, cc, or bcc)")
	}
	if req.Subject == "" {
		return nil, badRequest("subject is required")
	}
	for _, list := range [][]string{req.To, req.Cc, req.Bcc} {
		for _, addr := range list {
			if err := validation.ValidateEmail(addr); err != nil {
				return nil, badRequest("invalid recipient address " + addr + ": " + err.Error())
			}
		}
	}
	if req.Priority != "" && !validPriority(req.Priority) {
		return nil, badRequest("invalid priority: " + req.Priority + " (must be one of: high, normal, low)")
	}

	// Validation passed — now require a live client.
	if s.graphClient == nil {
		return nil, unavailable("Microsoft Graph client not initialised (check auth credentials)")
	}

	// Clone base config for runtime settings (VerboseMode, retries, mailbox, etc.)
	// and overlay request content. Content set in the server's MSGRAPH*
	// variables must not leak into every message.
	cfg := *s.msgraphBase
	cfg.Action = msgraph.ActionSendMail
	cfg.To, cfg.Cc, cfg.Bcc = req.To, req.Cc, req.Bcc
	cfg.Subject, cfg.Body, cfg.BodyHTML = req.Subject, req.Body, req.BodyHTML
	cfg.Priority = "normal"
	cfg.Template = ""
	cfg.TemplateVars = nil
	cfg.MIMEBase64 = ""
	cfg.AttachmentFiles = nil
	cfg.InlineAttachmentFiles = nil
	cfg.Headers = nil
	cfg.MessageID = ""
	if req.Priority != "" {
		cfg.Priority = strings.ToLower(req.Priority)
	}
	return &cfg, nil
}

// sendMsgraph validates req against the server's MS Graph base config and sends
// the message via Microsoft Graph. Transport-agnostic; csvLogger may be nil.
// Attachments are intentionally unsupported (the REST API omits them to avoid
// letting callers read arbitrary server-side files), and the MCP tool inherits
// that restriction by reusing this core.
func (s *Server) sendMsgraph(ctx context.Context, req msgraphSendRequest, prepared *queue.Message, csvLogger logger.Logger) *sendError {
	cfg, se := s.prepareMsgraph(req)
	if se != nil {
		return se
	}
	cfg.Prepared = prepared // nil: build it from cfg
	cfg.QueueTakesOver = prepared != nil

	sendCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	if err := msgraph.SendEmail(sendCtx, s.graphClient, cfg.Mailbox, cfg.To, cfg.Cc, cfg.Bcc, cfg.Subject, cfg.Body, cfg.BodyHTML, cfg.AttachmentFiles, cfg, csvLogger); err != nil {
		s.logger.Error("Graph sendmail failed", "error", err)
		return &sendError{kind: sendErrInternal, msg: "send failed", cause: err}
	}
	return nil
}

// prepareEWS validates req and overlays it on the server's base config.
func (s *Server) prepareEWS(req ewsSendRequest) (*ews.Config, *sendError) {
	if s.ewsBase == nil {
		return nil, unavailable("EWS not configured (set EWSHOST, EWSUSERNAME and EWSPASSWORD or EWSACCESSTOKEN)")
	}

	if len(req.To) == 0 {
		return nil, badRequest("to is required")
	}
	if req.Subject == "" {
		return nil, badRequest("subject is required")
	}
	if len(req.Bcc) > 0 {
		return nil, badRequest("bcc is not supported by EWS sendmail (use to or cc)")
	}
	for _, list := range [][]string{req.To, req.Cc} {
		for _, addr := range list {
			if err := validation.ValidateEmail(addr); err != nil {
				return nil, badRequest("invalid recipient address " + addr + ": " + err.Error())
			}
		}
	}

	// Clone base config (connection, auth, TLS, proxy, save-to-sent) and
	// overlay request content. Content-bearing base fields are cleared so a
	// server-side EWSTEMPLATE/EWSATTACHMENTS/EWSMESSAGEID cannot leak into
	// every message sent through the API.
	cfg := *s.ewsBase
	cfg.Action = ews.ActionSendMail
	cfg.To = req.To
	cfg.Cc = req.Cc
	cfg.Bcc = nil
	cfg.Subject = sanitizeEmailSubjectInput(req.Subject)
	cfg.Body = sanitizeEmailBodyInput(req.Body)
	cfg.BodyHTML = req.BodyHTML
	cfg.Template = ""
	cfg.TemplateVars = nil
	cfg.AttachmentFiles = nil
	cfg.InlineAttachmentFiles = nil
	cfg.Headers = nil
	cfg.MessageID = ""
	return &cfg, nil
}

// sendEWS validates req against the server's EWS base config and sends the
// message via EWS CreateItem. Transport-agnostic; csvLogger may be nil.
//
// Like the Graph path it carries message content only: attachments, templates
// and custom headers are never taken from the request (or from the server's
// EWS* content env vars), and the message is sent as the authenticated EWS
// user. EWS CreateItem as implemented here carries only To and Cc, so a
// non-empty bcc is rejected rather than silently dropped.
func (s *Server) sendEWS(ctx context.Context, req ewsSendRequest, prepared *queue.Message, csvLogger logger.Logger) *sendError {
	cfg, se := s.prepareEWS(req)
	if se != nil {
		return se
	}
	cfg.Prepared = prepared // nil: build it from cfg

	sendCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	if err := ews.SendMail(sendCtx, cfg, csvLogger, s.logger); err != nil {
		s.logger.Error("EWS sendmail failed", "error", err)
		return &sendError{kind: sendErrInternal, msg: "send failed", cause: err}
	}
	return nil
}

// prepareGmail validates req and overlays it on the server's base config.
func (s *Server) prepareGmail(req gmailSendRequest) (*gmail.Config, *sendError) {
	if s.gmailBase == nil {
		return nil, unavailable("Gmail not configured (set GMAILCREDENTIALS and GMAILMAILBOX, or GMAILBEARERTOKEN)")
	}

	if len(req.To) == 0 && len(req.Cc) == 0 && len(req.Bcc) == 0 {
		return nil, badRequest("at least one recipient is required (to, cc, or bcc)")
	}
	if req.Subject == "" {
		return nil, badRequest("subject is required")
	}
	for _, list := range [][]string{req.To, req.Cc, req.Bcc} {
		for _, addr := range list {
			if err := validation.ValidateEmail(addr); err != nil {
				return nil, badRequest("invalid recipient address " + addr + ": " + err.Error())
			}
		}
	}
	if req.Priority != "" && !validPriority(req.Priority) {
		return nil, badRequest("invalid priority: " + req.Priority + " (must be one of: high, normal, low)")
	}

	if s.gmailSvc == nil {
		return nil, unavailable("Gmail client not initialised (check auth credentials)")
	}

	cfg := *s.gmailBase
	cfg.Action = gmail.ActionSendMail
	cfg.To = req.To
	cfg.Cc = req.Cc
	cfg.Bcc = req.Bcc
	cfg.Subject = sanitizeEmailSubjectInput(req.Subject)
	cfg.Body = sanitizeEmailBodyInput(req.Body)
	cfg.BodyHTML = req.BodyHTML
	cfg.Priority = "normal"
	if req.Priority != "" {
		cfg.Priority = strings.ToLower(req.Priority)
	}
	cfg.Template = ""
	cfg.TemplateVars = nil
	cfg.RawEML = nil
	cfg.AttachmentFiles = nil
	cfg.InlineAttachmentFiles = nil
	cfg.Headers = nil
	return &cfg, nil
}

// sendGmail validates req against the server's Gmail base config and sends the
// message via the Gmail API as the configured mailbox. Transport-agnostic;
// csvLogger may be nil.
//
// Only message content comes from the request. Attachments, templates and
// custom headers are never taken from the request, and any set in the server's
// GMAIL* content env vars are cleared so they cannot leak into every message.
func (s *Server) sendGmail(ctx context.Context, req gmailSendRequest, prepared *queue.Message, csvLogger logger.Logger) *sendError {
	cfg, se := s.prepareGmail(req)
	if se != nil {
		return se
	}
	cfg.Prepared = prepared // nil: build it from cfg
	cfg.QueueTakesOver = prepared != nil

	sendCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	if err := gmail.SendEmail(sendCtx, s.gmailSvc, cfg, csvLogger); err != nil {
		s.logger.Error("Gmail sendmail failed", "error", err)
		return &sendError{kind: sendErrInternal, msg: "send failed", cause: err}
	}
	return nil
}

// validPriority reports whether p is one of the accepted priority values
// (case-insensitive).
func validPriority(p string) bool {
	switch strings.ToLower(p) {
	case "high", "normal", "low":
		return true
	default:
		return false
	}
}
