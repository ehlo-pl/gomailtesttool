package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

// clock lets a test skip waits.
type clock struct{ ahead atomic.Int64 }

func (c *clock) now() time.Time       { return time.Now().Add(time.Duration(c.ahead.Load())) }
func (c *clock) skip(d time.Duration) { c.ahead.Add(int64(d)) }

var overloadedErr = send.WithVerdict(errors.New("452 4.3.1 out of memory"), send.Verdict{Disposition: send.Overloaded})

func verdicts(o *PoolOptions) { o.Classify = send.VerdictOf }

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

func (f *fakeSender) counts() (calls, sent int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.sent
}

func TestOverloadedServerGetsFewAttempts(t *testing.T) {
	t.Parallel()
	s, c := newStore(t), &clock{}
	s.now = c.now
	const total = 1000
	if err := s.inTx(t.Context(), func(tx *sql.Tx) error { // much faster than Enqueue
		for i := range total {
			if _, err := tx.Exec(`INSERT INTO messages(id, backend, route, env_from, env_to, raw, state, created_at, queued_at, next_attempt_at)
				VALUES(?, 'smtp', ?, 'a', '["b"]', 'x', 'queued', 0, 0, 0)`, fmt.Sprint(i), testRoute); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var recovered atomic.Bool
	f := &fakeSender{send: func(context.Context, int) error {
		if recovered.Load() {
			return nil
		}
		return overloadedErr
	}}
	start(t, s, f, func(o *PoolOptions) { verdicts(o); o.Workers = 4; o.OnEvent = nil })

	waitFor(t, "pause", func() bool { p, _ := s.RoutePause(t.Context(), testRoute); return p != nil })
	time.Sleep(600 * time.Millisecond) // several polls
	first, _ := f.counts()
	if first > 4 {
		t.Fatalf("%d attempts before the pause, want at most one per worker", first)
	}
	for i := range 3 { // each trial fails and doubles the pause
		p, err := s.RoutePause(t.Context(), testRoute)
		if err != nil {
			t.Fatal(err)
		}
		if left, want := p.Until.Sub(c.now()), time.Minute<<i; left > want*11/10 || left < want-5*time.Second {
			t.Fatalf("pause %d lasts %v, want about %v", i, left, want)
		}
		c.skip(p.Until.Sub(c.now()) + time.Millisecond)
		waitFor(t, "trial", func() bool { n, _ := f.counts(); return n == first+i+1 })
		waitFor(t, "longer pause", func() bool { q, _ := s.RoutePause(t.Context(), testRoute); return q.Until.After(c.now()) })
		time.Sleep(300 * time.Millisecond)
		if n, _ := f.counts(); n != first+i+1 {
			t.Fatalf("%d attempts after pause %d, want one trial", n-first, i)
		}
	}
	if st, err := s.Stats(t.Context()); err != nil || st.Queued != total {
		t.Fatalf("stats %+v %v", st, err)
	}

	recovered.Store(true)
	c.skip(10 * time.Minute)
	waitFor(t, "delivery of all", func() bool { _, n := f.counts(); return n == total })
	if p, _ := s.RoutePause(t.Context(), testRoute); p != nil {
		t.Fatalf("route is still paused: %+v", p)
	}
}

func TestDeferredMessageDoesNotDelayOthers(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	grey := add(t, s, testRoute, "grey")
	for range 5 {
		add(t, s, testRoute, "x")
	}
	f := &fakeSender{send: func(_ context.Context, n int) error {
		if n == 1 {
			return send.WithVerdict(errors.New("450 greylisted"), send.Verdict{Disposition: send.Deferred})
		}
		return nil
	}}
	start(t, s, f, verdicts)
	waitFor(t, "others", func() bool { _, n := f.counts(); return n == 5 })
	if m := get(t, s, grey); m.State != StateQueued || m.Attempts != 1 {
		t.Fatalf("greylisted message: %+v", m)
	}
	if p, _ := s.RoutePause(t.Context(), testRoute); p != nil {
		t.Fatal("route was paused")
	}
}

func TestProcessesSharePauseAndTrial(t *testing.T) {
	t.Parallel()
	path, c := filepath.Join(t.TempDir(), "q.db"), &clock{}
	a, b := openTest(t, path), openTest(t, path)
	a.now, b.now = c.now, c.now
	for range 4 {
		add(t, a, testRoute, "x")
	}
	inFlight := claim(t, b)
	if _, err := a.PauseRoute(t.Context(), testRoute, claim(t, a), send.Verdict{Disposition: send.Overloaded}, "452"); err != nil {
		t.Fatal(err)
	}
	if claim(t, b) != nil {
		t.Fatal("the other process ignores the pause")
	}
	// A failure of a message sent before the pause does not extend it.
	if until, _ := b.PauseRoute(t.Context(), testRoute, inFlight, send.Verdict{Disposition: send.Overloaded}, "452"); until.Sub(c.now()) > 67*time.Second {
		t.Fatalf("pause was extended to %v", until.Sub(c.now()))
	}

	c.skip(2 * time.Minute)
	var trials atomic.Int32
	var trial atomic.Pointer[Message]
	var wg sync.WaitGroup
	for _, s := range []*Store{a, b, a, b} {
		wg.Go(func() {
			m, err := s.Claim(context.Background(), testRoute, time.Minute)
			if err != nil {
				t.Error(err)
			} else if m != nil {
				trials.Add(1)
				trial.Store(m)
			}
		})
	}
	wg.Wait()
	if trials.Load() != 1 || !trial.Load().trial {
		t.Fatalf("%d trials at the same time", trials.Load())
	}
	if err := b.OpenRoute(t.Context(), testRoute); err != nil {
		t.Fatal(err)
	}
	if claim(t, a) == nil {
		t.Fatal("route did not reopen for the other process")
	}
}

// While a delivery cannot be recorded, nothing is sent, and the message is not
// sent again.
func TestUnsavedDeliveryIsNotRepeated(t *testing.T) {
	t.Parallel()
	s, c := newStore(t), &clock{}
	s.now = c.now
	first := add(t, s, testRoute, "first")
	add(t, s, testRoute, "second")
	readOnly := func(on string) {
		if _, err := s.db.Exec("PRAGMA query_only = " + on); err != nil {
			t.Error(err)
		}
	}
	f := &fakeSender{send: func(_ context.Context, n int) error {
		if n == 1 {
			readOnly("ON")
		}
		return nil
	}}
	start(t, s, f, func(o *PoolOptions) { o.Workers = 2; o.Classify = send.VerdictOf })
	waitFor(t, "first send", func() bool { n, _ := f.counts(); return n >= 1 })
	time.Sleep(1500 * time.Millisecond)
	before, _ := f.counts()
	if before > 2 { // the other worker may have claimed the second message already
		t.Fatalf("%d sends while nothing can be recorded", before)
	}
	c.skip(2 * leaseTime) // the lease is over, but nobody else took the message
	readOnly("OFF")
	waitFor(t, "both recorded", func() bool { st, _ := s.Stats(t.Context()); return st.Sent == 2 })
	if n, _ := f.counts(); n != 2 {
		t.Fatalf("%d sends for 2 messages", n)
	}
	if m := get(t, s, first); m.Attempts != 1 {
		t.Fatalf("first message: %+v", m)
	}
}

func TestMessagesOfUnhandledRouteExpire(t *testing.T) {
	t.Parallel()
	s, c := newStore(t), &clock{}
	s.now = c.now
	id := add(t, s, "nobody.test:25", "x")
	forever := testMessage("nobody.test:25", "forever")
	if _, err := s.Enqueue(t.Context(), forever, EnqueueOptions{}); err != nil {
		t.Fatal(err)
	}
	c.skip(2 * time.Hour)
	_, events, _ := start(t, s, &fakeSender{}, nil) // a worker for another route
	if e := next(t, events); e.Status != EventFailed || e.Message.ID != id {
		t.Fatalf("event %+v", e)
	}
	if m := get(t, s, forever.ID); m.State != StateQueued {
		t.Fatalf("message without a maximum age is %s", m.State)
	}
}

func TestIdempotencyKey(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "q.db")
	stores := []*Store{openTest(t, path), openTest(t, path)}
	var stored, repeated atomic.Int32
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			earlier, err := stores[i%2].Enqueue(context.Background(), testMessage(testRoute, "x"), EnqueueOptions{Key: "k", Hash: "h", Limit: 1})
			switch {
			case err != nil:
				t.Error(err)
			case earlier == nil:
				stored.Add(1)
			default:
				repeated.Add(1)
			}
		})
	}
	wg.Wait()
	if stored.Load() != 1 || repeated.Load() != 7 {
		t.Fatalf("stored %d, repeated %d", stored.Load(), repeated.Load())
	}
	if _, err := stores[0].Enqueue(t.Context(), testMessage(testRoute, "y"), EnqueueOptions{Key: "k", Hash: "other"}); !errors.Is(err, ErrKeyReused) {
		t.Fatalf("err = %v", err)
	}
}

func TestMigrationFromV1(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "q.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	for _, q := range []string{schemaV1, "PRAGMA user_version = 1", fmt.Sprintf(`INSERT INTO messages(id, backend, route, env_from, env_to, raw, state, created_at, queued_at, next_attempt_at)
		VALUES('old', 'smtp', '%s', 'a', '["b"]', 'x', 'queued', %d, %d, %d)`, testRoute, now, now, now)} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	s := openTest(t, path)
	m := claim(t, s)
	if m == nil || m.ID != "old" || m.ExpiresAt.Sub(m.QueuedAt) != 24*time.Hour {
		t.Fatalf("message after migration: %+v", m)
	}
}

func TestWorkerActivity(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	_, _, stop := start(t, s, &fakeSender{}, nil)
	waitFor(t, "sign of life", func() bool { seen, _ := s.LastWorker(t.Context(), testRoute); return time.Since(seen) < time.Minute })
	stop()
	if seen, err := s.LastWorker(t.Context(), testRoute); err != nil || !seen.IsZero() {
		t.Fatalf("activity after the stop: %v %v", seen, err)
	}
}

func TestWrongPasswordIsTriedOnce(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	for range 20 {
		add(t, s, testRoute, "x")
	}
	f := &fakeSender{send: func(context.Context, int) error {
		time.Sleep(50 * time.Millisecond) // let the other workers catch up
		return send.WithVerdict(errors.New("535 no"), send.Verdict{Disposition: send.Refused})
	}}
	start(t, s, f, func(o *PoolOptions) { verdicts(o); o.Workers = 8 })
	waitFor(t, "pause", func() bool { p, _ := s.RoutePause(t.Context(), testRoute); return p != nil })
	time.Sleep(600 * time.Millisecond) // several polls
	if n, _ := f.counts(); n != 1 {
		t.Errorf("%d logins with a wrong password, want 1", n)
	}
	if p, _ := s.RoutePause(t.Context(), testRoute); time.Until(p.Until) < 14*time.Minute {
		t.Errorf("next login in %v, which could lock the account", time.Until(p.Until))
	}
}

func TestWorkersSendInParallelAfterLogin(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	const workers = 4
	for range 40 {
		add(t, s, testRoute, "x")
	}
	var active, most atomic.Int32
	f := &fakeSender{send: func(context.Context, int) error {
		n := active.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		active.Add(-1)
		return nil
	}}
	start(t, s, f, func(o *PoolOptions) { o.Workers = workers; o.OnEvent = nil })
	waitFor(t, "delivery", func() bool { _, n := f.counts(); return n == 40 })
	if most.Load() != workers {
		t.Errorf("at most %d parallel sends, want %d", most.Load(), workers)
	}
}

func TestShutdownDuringTrialKeepsPause(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	id := add(t, s, testRoute, "x")
	if _, err := s.PauseRoute(t.Context(), testRoute, nil, send.Verdict{Disposition: send.Unreachable}, "down"); err != nil {
		t.Fatal(err)
	}
	begun := make(chan struct{})
	f := &fakeSender{send: func(ctx context.Context, _ int) error {
		close(begun)
		<-ctx.Done() // until the grace period is over
		return ctx.Err()
	}}
	_, _, stop := start(t, s, f, verdicts)
	<-begun
	stop()
	var ms int64
	if err := s.db.QueryRow(`SELECT pause_ms FROM paused_routes WHERE route = ?`, testRoute).Scan(&ms); err != nil || ms != 1000 {
		t.Errorf("pause is %d ms, %v, want still 1000", ms, err)
	}
	if m := get(t, s, id); m.State != StateQueued || m.Attempts != 0 {
		t.Errorf("message %+v", m)
	}
}
