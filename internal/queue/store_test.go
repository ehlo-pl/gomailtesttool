package queue

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const testRoute = "mail.test:25"

func openTest(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func newStore(t *testing.T) *Store { return openTest(t, filepath.Join(t.TempDir(), "q.db")) }

func add(t *testing.T, s *Store, route, subject string) string {
	t.Helper()
	m := testMessage(route, subject)
	if _, err := s.Enqueue(t.Context(), m, EnqueueOptions{MaxAge: time.Hour}); err != nil {
		t.Fatal(err)
	}
	return m.ID
}

func testMessage(route, subject string) *Message {
	return &Message{Backend: BackendSMTP, Route: route, From: "a@test", To: []string{"b@test", "c@test"},
		Subject: subject, MessageID: subject + "@test", Raw: []byte("Subject: " + subject + "\r\n\r\nx")}
}

func claim(t *testing.T, s *Store) *Message {
	t.Helper()
	m, err := s.Claim(t.Context(), testRoute, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func get(t *testing.T, s *Store, id string) *Message {
	t.Helper()
	m, err := s.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func hasRaw(t *testing.T, s *Store, id string) bool {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT raw IS NOT NULL FROM messages WHERE id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

func TestLifecycleSurvivesReopen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sub", "q.db")
	s := openTest(t, path)
	id := add(t, s, testRoute, "one")
	add(t, s, "other.test:25", "foreign")
	_ = s.Close()

	s = openTest(t, path)
	m := claim(t, s)
	if m == nil || m.ID != id || len(m.To) != 2 || string(m.Raw) != "Subject: one\r\n\r\nx" || m.State != StateSending {
		t.Fatalf("claimed %+v", m)
	}
	if other := claim(t, s); other != nil {
		t.Fatalf("claimed a message of another route or twice: %+v", other)
	}
	if err := s.MarkSent(t.Context(), m, "250 OK"); err != nil {
		t.Fatal(err)
	}
	got := get(t, s, "<one@test>") // by Message-ID
	if got.ID != id || got.State != StateSent || got.Attempts != 1 || got.Response != "250 OK" || got.FinishedAt.IsZero() {
		t.Fatalf("sent message: %+v", got)
	}
	if hasRaw(t, s, id) {
		t.Fatal("content was kept after sending")
	}
	if _, err := s.Requeue(t.Context(), id); err == nil {
		t.Fatal("a sent message was requeued")
	}
	if _, err := s.Get(t.Context(), "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestExpiredLeaseIsTakenOver(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	add(t, s, testRoute, "one")
	first := claim(t, s)
	now = now.Add(2 * time.Minute)
	second := claim(t, s)
	if second == nil || second.ID != first.ID || second.Attempts != 1 {
		t.Fatalf("second claim: %+v", second)
	}
	if err := s.MarkSent(t.Context(), first, ""); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale owner: err = %v", err)
	}
	if err := s.MarkSent(t.Context(), second, ""); err != nil {
		t.Fatal(err)
	}
}

func TestRetryReleaseFailRequeueExpirePurge(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	ctx := t.Context()
	id := add(t, s, testRoute, "one")

	if err := s.Release(ctx, claim(t, s), "down"); err != nil {
		t.Fatal(err)
	}
	if m := get(t, s, id); m.Attempts != 0 || m.LastError != "down" {
		t.Fatalf("released: %+v", m)
	}
	if err := s.Retry(ctx, claim(t, s), now.Add(time.Minute), "451"); err != nil {
		t.Fatal(err)
	}
	if claim(t, s) != nil {
		t.Fatal("deferred message was claimed early")
	}
	now = now.Add(time.Minute)
	if err := s.Fail(ctx, claim(t, s), "550"); err != nil {
		t.Fatal(err)
	}
	if m := get(t, s, id); m.State != StateFailed || m.Attempts != 2 || !hasRaw(t, s, id) {
		t.Fatalf("failed: %+v", m)
	}
	now = now.Add(2 * time.Hour)
	if _, err := s.Requeue(ctx, id); err != nil {
		t.Fatal(err)
	}
	if gone, err := s.Expire(ctx); err != nil || len(gone) != 0 {
		t.Fatalf("requeued message expired by its old age: %v %v", gone, err)
	}
	now = now.Add(time.Hour)
	gone, err := s.Expire(ctx)
	if err != nil || len(gone) != 1 || gone[0].LastError != "expired; last error: 550" {
		t.Fatalf("expire: %+v %v", gone, err)
	}
	if n, err := s.Purge(ctx, StateSent, now.Add(time.Minute)); err != nil || n != 0 {
		t.Fatalf("purge sent: %d %v", n, err)
	}
	if n, err := s.Purge(ctx, "", now.Add(time.Minute)); err != nil || n != 1 {
		t.Fatalf("purge: %d %v", n, err)
	}
}

func TestEnqueueLimitAndStats(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	add(t, s, testRoute, "one")
	add(t, s, "other.test:25", "two")
	_, err := s.Enqueue(t.Context(), &Message{Route: testRoute, From: "a", To: []string{"b"}, Raw: []byte("x")}, EnqueueOptions{Limit: 2})
	if !errors.Is(err, ErrFull) {
		t.Fatalf("err = %v, want ErrFull", err)
	}
	claim(t, s)
	st, err := s.Stats(t.Context())
	if err != nil || st.Queued != 1 || st.Sending != 1 || st.WaitingByRoute[testRoute] != 1 || st.OldestQueued.IsZero() {
		t.Fatalf("stats: %+v %v", st, err)
	}
}

// Two stores stand for two processes working on one database.
func TestConcurrentClaims(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "q.db")
	stores := []*Store{openTest(t, path), openTest(t, path)}
	const total = 100
	for i := range total {
		add(t, stores[i%2], testRoute, fmt.Sprint(i))
	}
	var (
		mu   sync.Mutex
		seen = map[string]int{}
		wg   sync.WaitGroup
	)
	for i := range 6 {
		wg.Go(func() {
			s := stores[i%2]
			for {
				m, err := s.Claim(context.Background(), testRoute, time.Minute)
				if err != nil {
					t.Error(err)
					return
				}
				if m == nil {
					return
				}
				mu.Lock()
				seen[m.ID]++
				mu.Unlock()
				if err := s.MarkSent(context.Background(), m, ""); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if len(seen) != total {
		t.Fatalf("claimed %d messages, want %d", len(seen), total)
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("message %s claimed %d times", id, n)
		}
	}
}
