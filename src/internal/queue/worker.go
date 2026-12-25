package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

const (
	// sendTimeout limits one Send. It is long because a server may scan the
	// content before it confirms the message; giving up too early would send
	// the message twice.
	sendTimeout = 5 * time.Minute
	// leaseTime must be longer than sendTimeout.
	leaseTime = sendTimeout + time.Minute
	// shutdownGrace is the time a send in progress gets when the pool stops.
	shutdownGrace = 10 * time.Second
	// pollInterval is how often messages of other processes are looked for.
	pollInterval = 250 * time.Millisecond
	// idleTimeout closes the session of a worker without work.
	idleTimeout   = 30 * time.Second
	sweepInterval = time.Minute
	// storeTimeout limits recording a result.
	storeTimeout = 15 * time.Second

	// signOfLife is how often a worker reports that it is active.
	signOfLife = 15 * time.Second
)

// retryDelay is the wait of one message after its first, second, ... failed
// attempt: 1, 2, 4, ... 64 minutes.
func retryDelay(attempt int) time.Duration {
	return time.Minute << min(max(attempt, 1)-1, 6)
}

// Status of an Event.
const (
	EventSent   = "SENT"
	EventRetry  = "RETRY"
	EventFailed = "FAILED"
)

// Event reports the result of one delivery attempt.
type Event struct {
	Status   string
	Message  *Message
	Attempts int // including this one
	Response string
	Err      error
	NextTry  time.Time // for EventRetry
}

// PoolOptions configure a Pool.
type PoolOptions struct {
	Store     *Store
	Route     string // only messages of this route are delivered
	Workers   int
	Retention time.Duration // finished messages are deleted after this; 0 = never
	Drain     bool          // stop when the route has no unfinished message

	// NewSender opens a sender for one worker. It is closed when idle.
	NewSender func() (send.Sender, error)
	// Classify decides what happens to a message after a failed Send.
	Classify func(error) send.Verdict
	// OnEvent, if set, receives every result. Calls are serialized.
	OnEvent func(Event)
	Log     *slog.Logger
}

// Pool delivers the queued messages of one route.
type Pool struct {
	o    PoolOptions
	wake chan struct{}

	eventMu sync.Mutex
	// login is held by a worker from before it claims a message until its first
	// delivery over a new session succeeded or its failure is recorded. A wrong
	// password is thus tried once and not by every worker.
	login   sync.Mutex
	unsaved atomic.Int32 // deliveries whose result could not be stored yet
}

// NewPool checks o and returns a pool. Call Run to start it.
func NewPool(o PoolOptions) (*Pool, error) {
	if o.Store == nil || o.NewSender == nil || o.Classify == nil || o.Route == "" {
		return nil, errors.New("queue: store, route, sender and classifier are required")
	}
	if o.Workers < 1 {
		return nil, fmt.Errorf("queue: number of workers must be at least 1, got %d", o.Workers)
	}
	if o.Retention < 0 {
		return nil, errors.New("queue: retention must not be negative")
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return &Pool{o: o, wake: make(chan struct{}, o.Workers)}, nil
}

// Route returns the route that the pool delivers.
func (p *Pool) Route() string { return p.o.Route }

// Notify tells the pool that a message was added, so that it is sent without
// waiting for the next poll.
func (p *Pool) Notify() {
	select {
	case p.wake <- struct{}{}:
	default: // enough workers are being woken; they take all due messages
	}
}

// Run delivers messages until ctx is cancelled, or the route is empty with
// Drain. Sends in progress get shutdownGrace to finish.
func (p *Pool) Run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// sendCtx outlives ctx by the grace period.
	sendCtx, abort := context.WithCancel(context.WithoutCancel(ctx))
	defer abort()
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(shutdownGrace, abort) })
	defer stop()

	var wg sync.WaitGroup
	for range p.o.Workers {
		wg.Go(func() { p.work(ctx, sendCtx) })
	}
	p.dispatch(ctx)
	cancel()
	wg.Wait()
	goneCtx, done := context.WithTimeout(context.Background(), storeTimeout)
	defer done()
	_ = p.o.Store.workerGone(goneCtx, p.o.Route)
}

// dispatch wakes workers for messages that became due or came from another
// process, and does the housekeeping.
func (p *Pool) dispatch(ctx context.Context) {
	poll := time.NewTicker(pollInterval)
	defer poll.Stop()
	var nextSweep, nextSign time.Time
	for {
		if now := time.Now(); !now.Before(nextSign) {
			if err := p.o.Store.workerSeen(ctx, p.o.Route); err != nil && ctx.Err() == nil {
				p.o.Log.Error("Could not report worker activity", "error", err)
			}
			nextSign = now.Add(signOfLife)
		}
		if now := time.Now(); !now.Before(nextSweep) {
			p.sweep(ctx)
			nextSweep = now.Add(sweepInterval)
		}
		n, err := p.o.Store.due(ctx, p.o.Route, p.o.Workers)
		if err != nil && ctx.Err() == nil {
			p.o.Log.Error("Could not read the queue", "error", err)
		}
		for range n {
			p.Notify()
		}
		if p.o.Drain && err == nil && n == 0 {
			if left, err := p.o.Store.pending(ctx, p.o.Route); err == nil && left == 0 {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		}
	}
}

func (p *Pool) sweep(ctx context.Context) {
	expired, err := p.o.Store.Expire(ctx)
	if err != nil && ctx.Err() == nil {
		p.o.Log.Error("Could not expire queued messages", "error", err)
	}
	for _, m := range expired {
		p.emit(Event{Status: EventFailed, Message: m, Attempts: m.Attempts, Err: errors.New(m.LastError)})
	}
	if p.o.Retention > 0 {
		if _, err := p.o.Store.Purge(ctx, "", p.o.Store.now().Add(-p.o.Retention)); err != nil && ctx.Err() == nil {
			p.o.Log.Error("Could not delete old messages from the queue", "error", err)
		}
	}
}

// work is the loop of one worker. Its session stays open between messages.
func (p *Pool) work(ctx, sendCtx context.Context) {
	var sender send.Sender
	ready, holding := false, false // the session has delivered; p.login is held
	release := func() {
		if holding {
			p.login.Unlock()
			holding = false
		}
	}
	defer release()
	closeSender := func() {
		ready = false
		if sender != nil {
			_ = sender.Close()
			sender = nil
		}
	}
	defer closeSender()

	for ctx.Err() == nil {
		release()
		// While a delivery cannot be recorded, the next one could not be either.
		if p.unsaved.Load() > 0 {
			sleep(ctx, pollInterval)
			continue
		}
		if !ready {
			p.login.Lock()
			holding = true
			if ctx.Err() != nil {
				return
			}
		}
		m, err := p.o.Store.Claim(ctx, p.o.Route, leaseTime)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			release()
			p.o.Log.Error("Could not claim a queued message", "error", err)
			sleep(ctx, time.Second)
			continue
		}
		if m == nil {
			release()
			idle := time.NewTimer(idleTimeout)
			select {
			case <-ctx.Done():
			case <-p.wake:
			case <-idle.C:
				closeSender()
				select {
				case <-ctx.Done():
				case <-p.wake:
				}
			}
			idle.Stop()
			continue
		}

		if !m.ExpiresAt.IsZero() && p.o.Store.now().After(m.ExpiresAt) {
			p.endTrial(m)
			p.fail(m, expiredError(m), m.Attempts)
			continue
		}

		var res send.Result
		verdict := send.Verdict{Disposition: send.Setup}
		if sender == nil {
			sender, err = p.o.NewSender()
		}
		if err == nil {
			msgCtx, cancel := context.WithTimeout(sendCtx, sendTimeout)
			res, err = sender.Send(msgCtx, send.Message{From: m.From, To: m.To, Raw: m.Raw})
			cancel()
			if err != nil {
				verdict = p.o.Classify(err)
			} else {
				ready = true
				release()
			}
		} else {
			sender = nil
		}

		if m.trial && (err == nil || sendCtx.Err() == nil) { // a send cut short by the shutdown shows nothing
			p.finishTrial(m, err, verdict)
		}
		switch {
		case err == nil:
			p.sent(ctx, m, res)
		case sendCtx.Err() != nil:
			// Shutdown cut the send short; the next start continues with it.
			p.endTrial(m)
			p.record(m, "release", func(ctx context.Context) error { return p.o.Store.Release(ctx, m, "") })
		case verdict.Disposition.ConcernsRoute():
			p.pauseRoute(m, verdict, err)
			p.record(m, "release", func(ctx context.Context) error { return p.o.Store.Release(ctx, m, err.Error()) })
			closeSender()
		case verdict.Disposition == send.Permanent:
			p.fail(m, err, m.Attempts+1)
		default:
			p.retry(m, err, verdict.RetryAfter)
		}
	}
}

// finishTrial ends the pause of the route if the trial message m got an answer
// that shows that the server works again, also if it refused this message.
func (p *Pool) finishTrial(m *Message, err error, v send.Verdict) {
	if err == nil || v.Disposition == send.Permanent || v.Disposition == send.Deferred {
		if p.record(m, "open route", func(ctx context.Context) error { return p.o.Store.OpenRoute(ctx, m.Route) }) {
			p.o.Log.Info("Mail server accepts messages again", "route", m.Route)
		}
	} else if v.Disposition == send.Temporary {
		// The connection was lost: as bad as no connection.
		p.pauseRoute(m, send.Verdict{Disposition: send.Unreachable}, err)
	}
}

func (p *Pool) endTrial(m *Message) {
	if m.trial {
		p.record(m, "end trial", func(ctx context.Context) error { return p.o.Store.endTrial(ctx, m) })
	}
}

func (p *Pool) pauseRoute(m *Message, v send.Verdict, cause error) {
	p.record(m, "pause route", func(ctx context.Context) error {
		until, err := p.o.Store.PauseRoute(ctx, m.Route, m, v, cause.Error())
		if err == nil {
			p.o.Log.Warn("Mail server not usable, messages stay queued", "route", m.Route, "next_try", until.Format(time.RFC3339), "error", cause)
		}
		return err
	})
}

func expiredError(m *Message) error {
	if m.LastError == "" {
		return errors.New("expired")
	}
	return errors.New("expired; last error: " + m.LastError)
}

// sent records the delivery of m. Until that works, no worker claims another
// message, because m would be sent again once its lease runs out.
func (p *Pool) sent(ctx context.Context, m *Message, res send.Result) {
	mark := func(ctx context.Context) error { return p.o.Store.MarkSent(ctx, m, res.ServerResponse) }
	if !p.record(m, "mark as sent", mark) {
		p.unsaved.Add(1)
		defer p.unsaved.Add(-1)
		if !SaveResult(ctx, mark) {
			p.o.Log.Error("Message was delivered, but that could not be recorded; it may be sent again", "id", m.ID, "message_id", m.MessageID)
			return
		}
	}
	p.emit(Event{Status: EventSent, Message: m, Attempts: m.Attempts + 1, Response: res.ServerResponse})
}

// SaveResult repeats save, which stores the result of a delivery, until it
// works, the message belongs to somebody else, or ctx ends.
func SaveResult(ctx context.Context, save func(context.Context) error) bool {
	for pause := time.Second; ; pause = min(2*pause, 30*time.Second) {
		sleep(ctx, pause)
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
		err := save(saveCtx)
		cancel()
		if err == nil {
			return true
		}
		if errors.Is(err, ErrLeaseLost) || ctx.Err() != nil {
			return false
		}
	}
}

func (p *Pool) retry(m *Message, cause error, atLeast time.Duration) {
	at := p.o.Store.now().Add(wait(retryDelay(m.Attempts+1), atLeast))
	if p.record(m, "retry", func(ctx context.Context) error { return p.o.Store.Retry(ctx, m, at, cause.Error()) }) {
		p.emit(Event{Status: EventRetry, Message: m, Attempts: m.Attempts + 1, Err: cause, NextTry: at})
	}
}

func (p *Pool) fail(m *Message, cause error, attempts int) {
	if p.record(m, "mark as failed", func(ctx context.Context) error { return p.o.Store.Fail(ctx, m, cause.Error()) }) {
		p.emit(Event{Status: EventFailed, Message: m, Attempts: attempts, Err: cause})
	}
}

// record stores a result, also during shutdown.
func (p *Pool) record(m *Message, what string, update func(context.Context) error) bool {
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	if err := update(ctx); err != nil {
		p.o.Log.Error("Could not update a queued message", "id", m.ID, "operation", what, "error", err)
		return false
	}
	return true
}

func (p *Pool) emit(e Event) {
	attrs := []any{"id", e.Message.ID, "attempts", e.Attempts}
	switch e.Status {
	case EventSent:
		p.o.Log.Info("Queued message sent", attrs...)
	case EventRetry:
		p.o.Log.Warn("Queued message deferred", append(attrs, "next_try", e.NextTry.Format(time.RFC3339), "error", e.Err)...)
	default:
		p.o.Log.Error("Queued message failed", append(attrs, "error", e.Err)...)
	}
	if p.o.OnEvent != nil {
		p.eventMu.Lock()
		defer p.eventMu.Unlock()
		p.o.OnEvent(e)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
