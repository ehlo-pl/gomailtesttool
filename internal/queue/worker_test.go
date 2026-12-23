package queue

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

var (
	errTemp  = errors.New("451 later")
	errPerm  = errors.New("550 no")
	errSetup = errors.New("connection refused")
)

func classify(err error) send.Verdict {
	switch {
	case errors.Is(err, errPerm):
		return send.Verdict{Disposition: send.Permanent}
	case errors.Is(err, errSetup):
		return send.Verdict{Disposition: send.Unreachable, RetryAfter: 2 * time.Second}
	}
	return send.Verdict{Disposition: send.Deferred, RetryAfter: 2 * time.Minute}
}

type fakeSender struct {
	mu     sync.Mutex
	opened int
	sent   int
	send   func(ctx context.Context, n int) error // n counts calls from 1
	calls  int
}

func (f *fakeSender) open() (send.Sender, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened++
	return f, nil
}

func (f *fakeSender) Send(ctx context.Context, _ send.Message) (send.Result, error) {
	f.mu.Lock()
	f.calls++
	n := f.calls
	f.mu.Unlock()
	if f.send != nil {
		if err := f.send(ctx, n); err != nil {
			return send.Result{}, err
		}
	}
	f.mu.Lock()
	f.sent++
	f.mu.Unlock()
	return send.Result{ServerResponse: "2.0.0 OK"}, nil
}

func (f *fakeSender) Close() error { return nil }

// start runs a pool and returns its events and a function that stops it.
func start(t *testing.T, s *Store, f *fakeSender, change func(*PoolOptions)) (*Pool, <-chan Event, func()) {
	t.Helper()
	events := make(chan Event, 100)
	o := PoolOptions{Store: s, Route: testRoute, Workers: 1, NewSender: f.open, Classify: classify,
		OnEvent: func(e Event) { events <- e }}
	if change != nil {
		change(&o)
	}
	p, err := NewPool(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Error("pool did not stop")
		}
	}
	t.Cleanup(stop)
	return p, events, stop
}

func next(t *testing.T, events <-chan Event) Event {
	t.Helper()
	select {
	case e := <-events:
		return e
	case <-time.After(10 * time.Second):
		t.Fatal("no event")
		return Event{}
	}
}

func TestPoolSendsAndReusesSender(t *testing.T) {
	t.Parallel()
	s, f := newStore(t), &fakeSender{}
	add(t, s, testRoute, "before start")
	p, events, stop := start(t, s, f, nil)
	next(t, events)
	for range 5 {
		id := add(t, s, testRoute, "x")
		p.Notify()
		if e := next(t, events); e.Status != EventSent || e.Message.ID != id || e.Attempts != 1 {
			t.Fatalf("event %+v", e)
		}
	}
	stop()
	if f.opened != 1 || f.sent != 6 {
		t.Fatalf("opened %d senders for %d messages", f.opened, f.sent)
	}
}

func TestPoolFindsMessagesOfOtherProcess(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	_, events, _ := start(t, s, &fakeSender{}, nil)
	add(t, s, testRoute, "x") // no Notify
	if e := next(t, events); e.Status != EventSent {
		t.Fatalf("event %+v", e)
	}
}

func TestPoolTemporaryAndPermanentFailure(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	first, second := add(t, s, testRoute, "temp"), add(t, s, testRoute, "perm")
	f := &fakeSender{send: func(_ context.Context, n int) error { return []error{errTemp, errPerm}[n-1] }}
	_, events, _ := start(t, s, f, nil)

	if e := next(t, events); e.Status != EventRetry || e.Message.ID != first {
		t.Fatalf("event %+v", e)
	}
	if e := next(t, events); e.Status != EventFailed || e.Message.ID != second {
		t.Fatalf("event %+v", e)
	}
	m := get(t, s, first)
	if wait := time.Until(m.NextAttemptAt); m.State != StateQueued || m.Attempts != 1 || wait < 115*time.Second || wait > 2*time.Minute {
		t.Fatalf("deferred: %+v", m)
	}
	if m := get(t, s, second); m.State != StateFailed || m.LastError != errPerm.Error() {
		t.Fatalf("failed: %+v", m)
	}
}

func TestPoolSetupFailureCostsNoAttempt(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	add(t, s, testRoute, "x")
	f := &fakeSender{send: func(_ context.Context, n int) error {
		if n == 1 {
			return errSetup
		}
		return nil
	}}
	begun := time.Now()
	_, events, _ := start(t, s, f, nil)
	if e := next(t, events); e.Status != EventSent || e.Attempts != 1 {
		t.Fatalf("event %+v", e)
	}
	if d := time.Since(begun); d < 2*time.Second {
		t.Fatalf("resumed after %v, the server asked for 2 s", d)
	}
	if f.opened != 2 {
		t.Fatalf("sender opened %d times, want a new one after the failure", f.opened)
	}
}

func TestPoolExpiresOldMessages(t *testing.T) {
	t.Parallel()
	s, f := newStore(t), &fakeSender{}
	id := add(t, s, testRoute, "x")
	later := time.Now().Add(2 * time.Hour)
	s.now = func() time.Time { return later }
	_, events, _ := start(t, s, f, nil)
	if e := next(t, events); e.Status != EventFailed || e.Message.ID != id || f.sent != 0 {
		t.Fatalf("event %+v, sent %d", e, f.sent)
	}
}

func TestPoolFinishesSendOnShutdown(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	id := add(t, s, testRoute, "x")
	begun := make(chan struct{})
	finish := make(chan struct{})
	f := &fakeSender{send: func(ctx context.Context, _ int) error {
		close(begun)
		select {
		case <-finish:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	_, _, stop := start(t, s, f, nil)
	<-begun
	time.AfterFunc(200*time.Millisecond, func() { close(finish) })
	stop()
	if m := get(t, s, id); m.State != StateSent {
		t.Fatalf("message is %s", m.State)
	}
}

func TestPoolDrain(t *testing.T) {
	t.Parallel()
	s, f := newStore(t), &fakeSender{}
	for range 20 {
		add(t, s, testRoute, "x")
	}
	add(t, s, "other.test:25", "foreign")
	p, err := NewPool(PoolOptions{Store: s, Route: testRoute, Workers: 3, Drain: true, NewSender: f.open, Classify: classify})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	p.Run(ctx)
	if ctx.Err() != nil || f.sent != 20 {
		t.Fatalf("sent %d, ctx %v", f.sent, ctx.Err())
	}
}

func TestDelays(t *testing.T) {
	for attempt, want := range map[int]time.Duration{0: time.Minute, 1: time.Minute, 2: 2 * time.Minute, 6: 32 * time.Minute, 7: 64 * time.Minute, 99: 64 * time.Minute} {
		if got := retryDelay(attempt); got != want {
			t.Errorf("retryDelay(%d) = %v, want %v", attempt, got, want)
		}
	}
	for range 100 {
		if d := wait(time.Minute, 0); d < time.Minute || d > 66*time.Second {
			t.Fatalf("wait = %v", d)
		}
	}
	if d := wait(time.Minute, 5*time.Hour); d != maxRetryAfter {
		t.Errorf("wait with a long Retry-After = %v", d)
	}
}
