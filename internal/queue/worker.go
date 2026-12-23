package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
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

	minSetupPause = time.Second
	maxSetupPause = time.Minute
)

// retryDelays are the waits after the first, second, ... failed attempt. The
// last one repeats.
var retryDelays = []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute}

func retryDelay(attempt int) time.Duration {
	return retryDelays[min(max(attempt, 1), len(retryDelays))-1]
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
	MaxAge    time.Duration // messages waiting longer are failed; 0 = never
	Retention time.Duration // finished messages are deleted after this; 0 = never
	Drain     bool          // stop when the route has no unfinished message

	// NewSender opens a sender for one worker. It is closed when idle.
	NewSender func() (send.Sender, error)
	// Classify decides what happens to a message after a failed Send.
	Classify func(error) send.Disposition
	// OnEvent, if set, receives every result. Calls are serialized.
	OnEvent func(Event)
	Log     *slog.Logger
}

// Pool delivers the queued messages of one route.
type Pool struct {
	o    PoolOptions
	wake chan struct{}

	eventMu sync.Mutex
}

// NewPool checks o and returns a pool. Call Run to start it.
func NewPool(o PoolOptions) (*Pool, error) {
	if o.Store == nil || o.NewSender == nil || o.Classify == nil || o.Route == "" {
		return nil, errors.New("queue: store, route, sender and classifier are required")
	}
	if o.Workers < 1 {
		return nil, fmt.Errorf("queue: number of workers must be at least 1, got %d", o.Workers)
	}
	if o.MaxAge < 0 || o.Retention < 0 {
		return nil, errors.New("queue: maximum age and retention must not be negative")
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return &Pool{o: o, wake: make(chan struct{}, o.Workers)}, nil
}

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

	p.warnOtherRoutes(ctx)
	var wg sync.WaitGroup
	for range p.o.Workers {
		wg.Go(func() { p.work(ctx, sendCtx) })
	}
	p.dispatch(ctx)
	cancel()
	wg.Wait()
}

func (p *Pool) warnOtherRoutes(ctx context.Context) {
	st, err := p.o.Store.Stats(ctx)
	if err != nil {
		p.o.Log.Error("Could not read the queue", "error", err)
		return
	}
	for route, n := range st.WaitingByRoute {
		if route != p.o.Route {
			p.o.Log.Warn("Queued messages for another server are not delivered by this process",
				"route", route, "messages", n, "own_route", p.o.Route)
		}
	}
}

// dispatch wakes workers for messages that became due or came from another
// process, and does the housekeeping.
func (p *Pool) dispatch(ctx context.Context) {
	poll := time.NewTicker(pollInterval)
	defer poll.Stop()
	var nextSweep time.Time
	for {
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
	if p.o.MaxAge > 0 {
		expired, err := p.o.Store.Expire(ctx, p.o.Route, p.o.Store.now().Add(-p.o.MaxAge))
		if err != nil && ctx.Err() == nil {
			p.o.Log.Error("Could not expire queued messages", "error", err)
		}
		for _, m := range expired {
			p.emit(Event{Status: EventFailed, Message: m, Attempts: m.Attempts, Err: errors.New(m.LastError)})
		}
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
	closeSender := func() {
		if sender != nil {
			_ = sender.Close()
			sender = nil
		}
	}
	defer closeSender()

	var pause time.Duration
	for ctx.Err() == nil {
		m, err := p.o.Store.Claim(ctx, p.o.Route, leaseTime)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			p.o.Log.Error("Could not claim a queued message", "error", err)
			sleep(ctx, time.Second)
			continue
		}
		if m == nil {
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

		if p.o.MaxAge > 0 && p.o.Store.now().Sub(m.QueuedAt) > p.o.MaxAge {
			p.fail(m, expiredError(m), m.Attempts)
			continue
		}

		var res send.Result
		disposition := send.Setup
		if sender == nil {
			sender, err = p.o.NewSender()
		}
		if err == nil {
			msgCtx, cancel := context.WithTimeout(sendCtx, sendTimeout)
			res, err = sender.Send(msgCtx, send.Message{From: m.From, To: m.To, Raw: m.Raw})
			cancel()
			if err != nil {
				disposition = p.o.Classify(err)
			}
		} else {
			sender = nil
		}

		switch {
		case err == nil:
			pause = 0
			p.sent(m, res)
		case sendCtx.Err() != nil:
			// Shutdown cut the send short; the next start continues with it.
			p.record(m, "release", func(ctx context.Context) error { return p.o.Store.Release(ctx, m, "") })
		case disposition == send.Setup:
			p.record(m, "release", func(ctx context.Context) error { return p.o.Store.Release(ctx, m, err.Error()) })
			closeSender()
			pause = min(max(2*pause, minSetupPause), maxSetupPause)
			p.o.Log.Warn("Mail server not usable, messages stay queued", "route", p.o.Route, "retry_in", pause, "error", err)
			sleep(ctx, pause)
		case disposition == send.Permanent:
			pause = 0
			p.fail(m, err, m.Attempts+1)
		default:
			pause = 0
			p.retry(m, err)
		}
	}
}

func expiredError(m *Message) error {
	if m.LastError == "" {
		return errors.New("expired")
	}
	return errors.New("expired; last error: " + m.LastError)
}

func (p *Pool) sent(m *Message, res send.Result) {
	if p.record(m, "mark as sent", func(ctx context.Context) error { return p.o.Store.MarkSent(ctx, m, res.ServerResponse) }) {
		p.emit(Event{Status: EventSent, Message: m, Attempts: m.Attempts + 1, Response: res.ServerResponse})
	}
}

func (p *Pool) retry(m *Message, cause error) {
	at := p.o.Store.now().Add(retryDelay(m.Attempts + 1))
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
