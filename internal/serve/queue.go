package serve

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/protocols/smtp"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mailQueue makes the SMTP send path store messages instead of sending them.
type mailQueue struct {
	store  *queue.Store
	limit  int    // maximum number of unfinished messages; 0 = unlimited
	notify func() // wakes the delivery workers
}

// UseQueue switches SMTP sending to the persistent queue. Call it before Run.
func (s *Server) UseQueue(store *queue.Store, limit int, notify func()) {
	s.queue = &mailQueue{store: store, limit: limit, notify: notify}
}

// enqueueSMTP validates req and stores the message. The message is durable
// when it returns.
func (s *Server) enqueueSMTP(ctx context.Context, req smtpSendRequest) (string, *sendError) {
	cfg, se := s.prepareSMTP(req)
	if se != nil {
		return "", se
	}
	message, err := smtp.BuildQueued(cfg, s.logger)
	if err != nil {
		s.logger.Error("Could not build the message", "error", err)
		return "", internalError("could not build the message")
	}
	id, err := s.queue.store.Enqueue(ctx, message, s.queue.limit)
	if errors.Is(err, queue.ErrFull) {
		return "", unavailable("queue is full, try again later")
	}
	if err != nil {
		s.logger.Error("Could not queue the message", "error", err)
		return "", unavailable("could not queue the message")
	}
	s.queue.notify()
	return id, nil
}

type queueStatus struct {
	Queued              int   `json:"queued"`
	Sending             int   `json:"sending"`
	Sent                int   `json:"sent"`
	Failed              int   `json:"failed"`
	OldestQueuedSeconds int64 `json:"oldestQueuedSeconds"`
}

type queuedMessage struct {
	ID          string     `json:"id"`
	State       string     `json:"state"`
	Attempts    int        `json:"attempts"`
	MessageID   string     `json:"messageId"`
	Created     time.Time  `json:"created"`
	NextAttempt *time.Time `json:"nextAttempt,omitempty"`
	Finished    *time.Time `json:"finished,omitempty"`
	Response    string     `json:"response,omitempty"`
	LastError   string     `json:"lastError,omitempty"`
}

const queueDisabled = "queue is not enabled (start the server with --queue)"

func (s *Server) queueStatus(ctx context.Context) (*queueStatus, *sendError) {
	if s.queue == nil {
		return nil, unavailable(queueDisabled)
	}
	st, err := s.queue.store.Stats(ctx)
	if err != nil {
		s.logger.Error("Could not read the queue", "error", err)
		return nil, internalError("could not read the queue")
	}
	out := &queueStatus{Queued: st.Queued, Sending: st.Sending, Sent: st.Sent, Failed: st.Failed}
	if !st.OldestQueued.IsZero() {
		out.OldestQueuedSeconds = max(0, int64(time.Since(st.OldestQueued).Seconds()))
	}
	return out, nil
}

// queuedMessage returns the state of a message, or nil if it does not exist.
func (s *Server) queuedMessage(ctx context.Context, id string) (*queuedMessage, *sendError) {
	if s.queue == nil {
		return nil, unavailable(queueDisabled)
	}
	m, err := s.queue.store.Get(ctx, id)
	if errors.Is(err, queue.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		s.logger.Error("Could not read the queue", "error", err)
		return nil, internalError("could not read the queue")
	}
	out := &queuedMessage{ID: m.ID, State: string(m.State), Attempts: m.Attempts, MessageID: m.MessageID,
		Created: m.CreatedAt.UTC(), Response: m.Response, LastError: m.LastError}
	if m.State == queue.StateQueued {
		t := m.NextAttemptAt.UTC()
		out.NextAttempt = &t
	}
	if !m.FinishedAt.IsZero() {
		t := m.FinishedAt.UTC()
		out.Finished = &t
	}
	return out, nil
}

func (s *Server) handleQueueStatus(w http.ResponseWriter, r *http.Request) {
	st, se := s.queueStatus(r.Context())
	if se != nil {
		writeSendError(w, se)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleQueuedMessage(w http.ResponseWriter, r *http.Request) {
	m, se := s.queuedMessage(r.Context(), r.PathValue("id"))
	switch {
	case se != nil:
		writeSendError(w, se)
	case m == nil:
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Message: queue.ErrNotFound.Error()})
	default:
		writeJSON(w, http.StatusOK, m)
	}
}

type queueStatusRequest struct {
	ID string `json:"id,omitempty" jsonschema:"queue ID returned by smtp_sendmail; leave out for the totals of the queue"`
}

// mcpQueueStatus is the queue_status tool handler.
func (s *Server) mcpQueueStatus(ctx context.Context, _ *mcp.CallToolRequest, req queueStatusRequest) (*mcp.CallToolResult, any, error) {
	if req.ID == "" {
		st, se := s.queueStatus(ctx)
		if se != nil {
			return toolError(se.msg), nil, nil
		}
		return toolText(fmt.Sprintf("Queue: %d queued, %d sending, %d sent, %d failed. Oldest waiting message: %d s.",
			st.Queued, st.Sending, st.Sent, st.Failed, st.OldestQueuedSeconds)), nil, nil
	}
	m, se := s.queuedMessage(ctx, req.ID)
	if se != nil {
		return toolError(se.msg), nil, nil
	}
	if m == nil {
		return toolError(queue.ErrNotFound.Error()), nil, nil
	}
	text := []string{fmt.Sprintf("Message %s: %s, attempts: %d.", m.ID, m.State, m.Attempts)}
	if m.NextAttempt != nil {
		text = append(text, "Next attempt: "+m.NextAttempt.Format(time.RFC3339)+".")
	}
	if m.Response != "" {
		text = append(text, "Server response: "+m.Response)
	}
	if m.LastError != "" {
		text = append(text, "Last error: "+m.LastError)
	}
	return toolText(strings.Join(text, "\n")), nil, nil
}
