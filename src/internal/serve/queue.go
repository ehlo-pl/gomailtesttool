package serve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/ews"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/gmail"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/msgraph"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/smtp"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// QueueOptions configure queueing in the server.
type QueueOptions struct {
	Mode   queue.Mode // auto or always
	Store  *queue.Store
	Limit  int                       // maximum number of unfinished messages; 0 = unlimited
	MaxAge time.Duration             // give up on a message after this time; 0 = never
	Serves func(backend string) bool // whether workers deliver for backend
	Notify func(backend string)      // wakes the delivery workers
	// Context ends when the server stops; saving results is given up then.
	Context context.Context
}

// UseQueue enables the persistent queue. Call it before Run.
func (s *Server) UseQueue(o QueueOptions) { s.queue = &o }

// QueueBroken tells the server that the queue should be there but is not:
// messages are sent directly, and requests that depend on it are refused.
func (s *Server) QueueBroken() { s.queueBroken = true }

// outgoing is one send request.
type outgoing struct {
	backend string // queue.BackendSMTP
	name    string // for the CSV log, "smtp-sendmail"
	label   string // for people, "SMTP"
	// build validates the request and builds the message for the queue.
	build func() (*queue.Message, *sendError)
	// send sends the message built before, or builds it if that is nil.
	send    func(ctx context.Context, m *queue.Message, csvLogger logger.Logger) *sendError
	request any    // content of the request
	key     string // idempotency key given by the client, may be empty
}

func (s *Server) smtpOutgoing(req smtpSendRequest) outgoing {
	key := req.IdempotencyKey
	req.IdempotencyKey = "" // not part of the content
	return outgoing{queue.BackendSMTP, "smtp-sendmail", "SMTP", func() (*queue.Message, *sendError) {
		cfg, se := s.prepareSMTP(req)
		if se != nil {
			return nil, se
		}
		return s.built(smtp.BuildQueued(cfg, s.logger))
	}, func(ctx context.Context, m *queue.Message, l logger.Logger) *sendError {
		return s.sendSMTP(ctx, req, m, l)
	}, req, key}
}

func (s *Server) msgraphOutgoing(req msgraphSendRequest) outgoing {
	key := req.IdempotencyKey
	req.IdempotencyKey = "" // not part of the content
	return outgoing{queue.BackendGraph, "msgraph-sendmail", "Microsoft Graph", func() (*queue.Message, *sendError) {
		cfg, se := s.prepareMsgraph(req)
		if se != nil {
			return nil, se
		}
		return s.built(msgraph.BuildQueued(cfg))
	}, func(ctx context.Context, m *queue.Message, l logger.Logger) *sendError {
		return s.sendMsgraph(ctx, req, m, l)
	}, req, key}
}

func (s *Server) ewsOutgoing(req ewsSendRequest) outgoing {
	key := req.IdempotencyKey
	req.IdempotencyKey = "" // not part of the content
	return outgoing{queue.BackendEWS, "ews-sendmail", "EWS", func() (*queue.Message, *sendError) {
		cfg, se := s.prepareEWS(req)
		if se != nil {
			return nil, se
		}
		return s.built(ews.BuildQueued(cfg, s.logger))
	}, func(ctx context.Context, m *queue.Message, l logger.Logger) *sendError {
		return s.sendEWS(ctx, req, m, l)
	}, req, key}
}

func (s *Server) gmailOutgoing(req gmailSendRequest) outgoing {
	key := req.IdempotencyKey
	req.IdempotencyKey = "" // not part of the content
	return outgoing{queue.BackendGmail, "gmail-sendmail", "Gmail", func() (*queue.Message, *sendError) {
		cfg, se := s.prepareGmail(req)
		if se != nil {
			return nil, se
		}
		return s.built(gmail.BuildQueued(cfg))
	}, func(ctx context.Context, m *queue.Message, l logger.Logger) *sendError {
		return s.sendGmail(ctx, req, m, l)
	}, req, key}
}

func (s *Server) built(m *queue.Message, err error) (*queue.Message, *sendError) {
	if err != nil {
		s.logger.Error("Could not build the message", "error", err)
		return nil, internalError("could not build the message")
	}
	return m, nil
}

// accepted is the good result of a send request.
type accepted struct {
	queued bool   // stored for later delivery, otherwise sent
	id     string // queue ID, if the message is stored
	reason string // why it was not sent at once, if that was tried or skipped
}

const maxKeyLength = 200

// hash identifies the content of the request.
func (o outgoing) hash() (string, *sendError) {
	data, err := json.Marshal(o.request)
	if err != nil {
		return "", internalError("could not read the request")
	}
	sum := sha256.Sum256(append([]byte(o.name+"\n"), data...))
	return hex.EncodeToString(sum[:]), nil
}

// deliver sends or queues a message. newLog opens the CSV log for a direct
// send; it may return nil.
func (s *Server) deliver(ctx context.Context, o outgoing, newLog func(name string) logger.Logger) (accepted, *sendError) {
	direct := func(ctx context.Context, m *queue.Message) (*queue.HeldLog, func(), *sendError) {
		csv := newLog(o.name)
		held := queue.HoldLog(csv)
		done := func() {
			held.Release()
			if csv != nil {
				_ = csv.Close()
			}
		}
		return held, done, o.send(ctx, m, held.Logger())
	}
	directOnly := func() (accepted, *sendError) {
		_, done, se := direct(ctx, nil)
		done()
		return accepted{}, se
	}

	q := s.queue
	if q == nil {
		if o.key != "" {
			if s.queueBroken {
				return accepted{}, unavailable("the queue is not available, so the idempotency key cannot be honoured")
			}
			s.logger.Warn("Idempotency key ignored, the queue is off")
		}
		return directOnly()
	}

	// Before the message is built for the queue: a backend that the queue cannot
	// use may still send directly.
	if q.Mode != queue.ModeAlways && !q.Serves(o.backend) {
		if o.key != "" {
			return accepted{}, unavailable("the queue is not available for this backend, so the idempotency key cannot be honoured")
		}
		return directOnly()
	}

	m, se := o.build()
	if se != nil {
		return accepted{}, se
	}
	if len(o.key) > maxKeyLength {
		return accepted{}, badRequest(fmt.Sprintf("idempotency key is too long (at most %d characters)", maxKeyLength))
	}
	opts := queue.EnqueueOptions{Limit: q.Limit, MaxAge: q.MaxAge, Key: o.key}
	if o.key != "" {
		if opts.Hash, se = o.hash(); se != nil {
			return accepted{}, se
		}
	}

	if q.Mode == queue.ModeAlways {
		return s.store(ctx, m, opts, "")
	}

	// auto: do not bother a server that is known to refuse messages.
	pause, err := q.Store.RoutePause(ctx, m.Route)
	if err != nil {
		s.logger.Error("Could not read the queue", "error", err)
	}
	if pause != nil {
		got, se := s.store(ctx, m, opts, "deliveries are paused: "+pause.Reason)
		if se == nil || o.key != "" {
			return got, se
		}
		// The queue is full or broken; the server is the last chance.
	}

	if o.key != "" {
		return s.deliverKeyed(ctx, o, m, opts, direct)
	}
	held, done, se := direct(ctx, m)
	defer done()
	if se == nil || se.cause == nil || errors.Is(ctx.Err(), context.Canceled) {
		return accepted{}, se
	}
	verdict := send.VerdictOf(se.cause)
	if !verdict.Disposition.WorthQueueing() {
		return accepted{}, se
	}
	opts.Failed, opts.Verdict = se.cause, verdict
	if err := q.Store.EnqueueFailed(ctx, m, opts); err != nil {
		s.logger.Error("The message could not be queued either", "error", err)
		return accepted{}, se
	}
	held.ReleaseQueued(se.cause)
	q.Notify(m.Backend)
	return accepted{queued: true, id: m.ID, reason: se.cause.Error()}, nil
}

// deliverKeyed sends a message with an idempotency key. It is recorded as
// being sent first, so that a second request with the key cannot send it too.
func (s *Server) deliverKeyed(ctx context.Context, o outgoing, m *queue.Message, opts queue.EnqueueOptions,
	direct func(context.Context, *queue.Message) (*queue.HeldLog, func(), *sendError)) (accepted, *sendError) {
	q := s.queue
	opts.Claim = true
	earlier, err := q.Store.Enqueue(ctx, m, opts)
	if earlier != nil || err != nil {
		return s.stored(m, earlier, err, "")
	}
	// The client may go away, but the result must be recorded.
	ctx = context.WithoutCancel(ctx)
	held, done, se := direct(ctx, m)
	defer done()

	result := accepted{id: m.ID}
	save := func(ctx context.Context) error { return q.Store.MarkSent(ctx, m, "sent directly") }
	if se != nil {
		cause := se.cause
		if cause == nil {
			cause = se
		}
		se.id = m.ID
		if v := send.VerdictOf(cause); v.Disposition.WorthQueueing() {
			held.ReleaseQueued(cause)
			result.queued, result.reason, se = true, cause.Error(), nil
			save = func(ctx context.Context) error { return q.Store.Defer(ctx, m, v, cause) }
		} else {
			save = func(ctx context.Context) error { return q.Store.Fail(ctx, m, cause.Error()) }
		}
	}
	if err := save(ctx); err != nil {
		s.logger.Error("Could not record the result of a message, trying again", "id", m.ID, "error", err)
		go func() {
			if !queue.SaveResult(q.Context, save) {
				s.logger.Error("The result of a message could not be recorded; it may be sent again", "id", m.ID)
			}
		}()
	}
	return result, se
}

// store puts the message in the queue.
func (s *Server) store(ctx context.Context, m *queue.Message, opts queue.EnqueueOptions, reason string) (accepted, *sendError) {
	earlier, err := s.queue.Store.Enqueue(ctx, m, opts)
	if err == nil && earlier == nil {
		s.queue.Notify(m.Backend)
	}
	return s.stored(m, earlier, err, reason)
}

// stored turns the result of Enqueue into an answer. For a repeated request
// that is the current state of the first message.
func (s *Server) stored(m, earlier *queue.Message, err error, reason string) (accepted, *sendError) {
	switch {
	case errors.Is(err, queue.ErrFull):
		return accepted{}, unavailable("queue is full, try again later")
	case errors.Is(err, queue.ErrKeyReused):
		return accepted{}, &sendError{kind: sendErrConflict, msg: err.Error()}
	case err != nil:
		s.logger.Error("Could not queue the message", "error", err)
		return accepted{}, unavailable("could not queue the message")
	case earlier == nil:
		return accepted{queued: true, id: m.ID, reason: reason}, nil
	case earlier.State == queue.StateFailed:
		return accepted{}, &sendError{kind: sendErrInternal, msg: "send failed", id: earlier.ID}
	}
	return accepted{queued: earlier.State != queue.StateSent, id: earlier.ID, reason: earlier.LastError}, nil
}

// respond handles a decoded REST send request.
func (s *Server) respond(w http.ResponseWriter, r *http.Request, o outgoing) {
	if key := r.Header.Get("Idempotency-Key"); key != "" {
		o.key = key
	}
	got, se := s.deliver(r.Context(), o, func(name string) logger.Logger { return newServeCSVLogger(s.logger, name) })
	switch {
	case se != nil:
		writeSendError(w, se)
	case got.queued:
		writeJSON(w, http.StatusAccepted, apiResponse{Status: "queued", ID: got.id, Reason: got.reason})
	default:
		writeJSON(w, http.StatusOK, apiResponse{Status: "ok", ID: got.id})
	}
}

// mcpRespond handles a sendmail tool call. Failures become error tool results.
// No CSV log is written: in stdio mode the logger's "Logging to:" stdout banner
// would corrupt the JSON-RPC channel, and the send core tolerates nil.
func (s *Server) mcpRespond(ctx context.Context, o outgoing) (*mcp.CallToolResult, any, error) {
	got, se := s.deliver(ctx, o, func(string) logger.Logger { return nil })
	switch {
	case se != nil:
		return toolError(se.msg), nil, nil
	case got.queued:
		text := "Email queued for delivery via " + o.label + ", id " + got.id + "; it is not delivered yet."
		if got.reason != "" {
			text += " Reason: " + got.reason + "."
		}
		return toolText(text + " Use queue_status with this id to check the delivery."), nil, nil
	}
	return toolText("Email sent via " + o.label + "."), nil, nil
}

type queueStatus struct {
	Queued              int   `json:"queued"`
	Sending             int   `json:"sending"`
	Sent                int   `json:"sent"`
	Failed              int   `json:"failed"`
	OldestQueuedSeconds int64 `json:"oldestQueuedSeconds"`

	PausedRoutes       []pausedRoute   `json:"pausedRoutes"`
	RecentFailures     []recentFailure `json:"recentFailures"`
	LastWorkerActivity *time.Time      `json:"lastWorkerActivity,omitempty"`
}

type pausedRoute struct {
	Route   string    `json:"route"`
	Reason  string    `json:"reason"`
	NextTry time.Time `json:"nextTry"`
}

type recentFailure struct {
	ID        string    `json:"id"`
	Finished  time.Time `json:"finished"`
	LastError string    `json:"lastError"`
}

const maxRecentFailures = 10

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

const queueDisabled = "queue is not enabled (see --queue)"

func (s *Server) queueStatus(ctx context.Context) (*queueStatus, *sendError) {
	if s.queue == nil {
		return nil, unavailable(queueDisabled)
	}
	st, err := s.queue.Store.Stats(ctx)
	if err != nil {
		s.logger.Error("Could not read the queue", "error", err)
		return nil, internalError("could not read the queue")
	}
	out := &queueStatus{Queued: st.Queued, Sending: st.Sending, Sent: st.Sent, Failed: st.Failed}
	if !st.OldestQueued.IsZero() {
		out.OldestQueuedSeconds = max(0, int64(time.Since(st.OldestQueued).Seconds()))
	}
	pauses, err := s.queue.Store.Pauses(ctx)
	if err == nil {
		out.PausedRoutes = make([]pausedRoute, len(pauses))
		for i, p := range pauses {
			out.PausedRoutes[i] = pausedRoute{Route: p.Route, Reason: p.Reason, NextTry: p.Until.UTC()}
		}
		var failed []*queue.Message
		failed, err = s.queue.Store.RecentFailures(ctx, maxRecentFailures)
		out.RecentFailures = make([]recentFailure, len(failed))
		for i, m := range failed {
			out.RecentFailures[i] = recentFailure{ID: m.ID, Finished: m.FinishedAt.UTC(), LastError: m.LastError}
		}
	}
	if err == nil {
		var seen time.Time
		if seen, err = s.queue.Store.LastWorker(ctx, ""); !seen.IsZero() {
			seen = seen.UTC()
			out.LastWorkerActivity = &seen
		}
	}
	if err != nil {
		s.logger.Error("Could not read the queue", "error", err)
		return nil, internalError("could not read the queue")
	}
	return out, nil
}

// queueHealth sums up the queue in one word: ok, paused (a server refuses
// messages) or stalled (no worker is active, or the database fails).
func (s *Server) queueHealth(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	seen, err := s.queue.Store.LastWorker(ctx, "")
	if err != nil || time.Since(seen) > queue.WorkerTimeout {
		return "stalled"
	}
	pauses, err := s.queue.Store.Pauses(ctx)
	switch {
	case err != nil:
		return "stalled"
	case len(pauses) > 0:
		return "paused"
	}
	return "ok"
}

// queuedMessage returns the state of a message, or nil if it does not exist.
func (s *Server) queuedMessage(ctx context.Context, id string) (*queuedMessage, *sendError) {
	if s.queue == nil {
		return nil, unavailable(queueDisabled)
	}
	m, err := s.queue.Store.Get(ctx, id)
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
	ID string `json:"id,omitempty" jsonschema:"queue ID returned by a sendmail tool; leave out for the totals of the queue"`
}

// mcpQueueStatus is the queue_status tool handler.
func (s *Server) mcpQueueStatus(ctx context.Context, _ *mcp.CallToolRequest, req queueStatusRequest) (*mcp.CallToolResult, any, error) {
	if req.ID == "" {
		st, se := s.queueStatus(ctx)
		if se != nil {
			return toolError(se.msg), nil, nil
		}
		text := []string{fmt.Sprintf("Queue: %d queued, %d sending, %d sent, %d failed. Oldest waiting message: %d s.",
			st.Queued, st.Sending, st.Sent, st.Failed, st.OldestQueuedSeconds)}
		for _, p := range st.PausedRoutes {
			text = append(text, fmt.Sprintf("Paused: %s, next try %s: %s", p.Route, p.NextTry.Format(time.RFC3339), p.Reason))
		}
		for _, f := range st.RecentFailures {
			text = append(text, "Failed: "+f.ID+": "+f.LastError)
		}
		return toolText(strings.Join(text, "\n")), nil, nil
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
