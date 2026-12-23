//go:build !integration
// +build !integration

package serve

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
)

const autoRoute = "smtp.example.com:587"

func newAutoServer(t *testing.T) (*Server, *queue.Store) {
	t.Helper()
	store, err := queue.Open(t.Context(), filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	srv := newTestServer(baseSmtpConfig(), nil)
	srv.UseQueue(QueueOptions{Mode: queue.ModeAuto, Store: store, MaxAge: time.Hour, Context: t.Context(),
		Serves: func(string) bool { return true }, Notify: func(string) {}})
	return srv, store
}

// request is an SMTP request whose direct send ends with result.
func (s *Server) testRequest(subject, key string, sends *atomic.Int32, result func() error) outgoing {
	o := s.smtpOutgoing(smtpSendRequest{To: []string{"to@example.com"}, Subject: subject, IdempotencyKey: key})
	o.send = func(context.Context, *queue.Message, logger.Logger) *sendError {
		sends.Add(1)
		if err := result(); err != nil {
			return &sendError{kind: sendErrInternal, msg: "send failed", cause: err}
		}
		return nil
	}
	return o
}

func respond(srv *Server, o outgoing) (int, apiResponse) {
	rr := httptest.NewRecorder()
	srv.respond(rr, httptest.NewRequest("POST", "/smtp/sendmail", nil), o)
	var body apiResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &body)
	return rr.Code, body
}

func failure(d send.Disposition) func() error {
	return func() error { return send.WithVerdict(errors.New("server says no"), send.Verdict{Disposition: d}) }
}

func TestAuto_Outcomes(t *testing.T) {
	for name, tt := range map[string]struct {
		result func() error
		code   int
		status string
	}{
		"sent":            {func() error { return nil }, 200, "ok"},
		"overloaded":      {failure(send.Overloaded), 202, "queued"},
		"deferred":        {failure(send.Deferred), 202, "queued"},
		"unreachable":     {failure(send.Unreachable), 202, "queued"},
		"refused":         {failure(send.Permanent), 500, "error"},
		"login":           {failure(send.Refused), 500, "error"},
		"unknown outcome": {failure(send.Temporary), 500, "error"},
	} {
		for _, key := range []string{"", "key"} {
			srv, store := newAutoServer(t)
			var sends atomic.Int32
			code, body := respond(srv, srv.testRequest("Hi", key, &sends, tt.result))
			if code != tt.code || body.Status != tt.status || sends.Load() != 1 {
				t.Errorf("%s, key %q: %d %+v", name, key, code, body)
				continue
			}
			if tt.status != "queued" {
				continue
			}
			m, err := store.Get(t.Context(), body.ID)
			if err != nil || m.State != queue.StateQueued || m.Attempts != 1 || body.Reason != "server says no" {
				t.Errorf("%s, key %q: message %+v, %v, reason %q", name, key, m, err, body.Reason)
			}
		}
	}
}

func TestAuto_PausedRouteQueuesAtOnce(t *testing.T) {
	srv, store := newAutoServer(t)
	var sends atomic.Int32
	if code, _ := respond(srv, srv.testRequest("1", "", &sends, failure(send.Overloaded))); code != 202 {
		t.Fatalf("first: %d", code)
	}
	code, body := respond(srv, srv.testRequest("2", "", &sends, failure(send.Overloaded)))
	if code != 202 || sends.Load() != 1 || !strings.Contains(body.Reason, "paused") {
		t.Fatalf("second: %d %+v after %d sends", code, body, sends.Load())
	}
	if m, _ := store.Get(t.Context(), body.ID); m.Attempts != 0 {
		t.Fatalf("message that was not tried has %d attempts", m.Attempts)
	}
	rr := call(srv, "GET", "/queue", "", "testkey")
	if !strings.Contains(rr.Body.String(), `"route":"`+autoRoute+`"`) {
		t.Fatalf("status: %s", rr.Body)
	}
}

func TestAuto_SimultaneousRequestsWithOneKey(t *testing.T) {
	srv, _ := newAutoServer(t)
	var (
		sends atomic.Int32
		wg    sync.WaitGroup
		mu    sync.Mutex
		ids   = map[string]bool{}
	)
	for range 6 {
		wg.Go(func() {
			code, body := respond(srv, srv.testRequest("Hi", "k", &sends, func() error { time.Sleep(300 * time.Millisecond); return nil }))
			if code != 200 && code != 202 {
				t.Errorf("code %d", code)
			}
			mu.Lock()
			ids[body.ID] = true
			mu.Unlock()
		})
	}
	wg.Wait()
	if sends.Load() != 1 || len(ids) != 1 {
		t.Fatalf("%d sends, ids %v", sends.Load(), ids)
	}
	if code, body := respond(srv, srv.testRequest("Hi", "k", &sends, nil)); code != 200 || !ids[body.ID] {
		t.Errorf("repeated later: %d %+v", code, body)
	}
	if code, _ := respond(srv, srv.testRequest("Other", "k", &sends, nil)); code != http.StatusUnprocessableEntity {
		t.Errorf("same key, other content: %d", code)
	}
}

func TestAuto_KeyedFailureIsRepeated(t *testing.T) {
	srv, _ := newAutoServer(t)
	var sends atomic.Int32
	_, first := respond(srv, srv.testRequest("Hi", "k", &sends, failure(send.Permanent)))
	code, second := respond(srv, srv.testRequest("Hi", "k", &sends, nil))
	if code != 500 || second.ID == "" || second.ID != first.ID || sends.Load() != 1 {
		t.Fatalf("%d %+v, first %+v", code, second, first)
	}
}

func TestBrokenQueue(t *testing.T) {
	srv := newTestServer(baseSmtpConfig(), nil)
	srv.QueueBroken()
	var sends atomic.Int32
	if code, _ := respond(srv, srv.testRequest("Hi", "", &sends, func() error { return nil })); code != 200 {
		t.Errorf("without key: %d", code)
	}
	if code, _ := respond(srv, srv.testRequest("Hi", "k", &sends, func() error { return nil })); code != 503 || sends.Load() != 1 {
		t.Errorf("with key: %d after %d sends", code, sends.Load())
	}
}

func TestHealth(t *testing.T) {
	srv, store := newAutoServer(t)
	health := func() string { return call(srv, "GET", "/health", "", "").Body.String() }
	if h := health(); !strings.Contains(h, `"queue":"stalled"`) {
		t.Errorf("without worker: %s", h)
	}
	pool, err := queue.NewPool(queue.PoolOptions{Store: store, Route: autoRoute, Workers: 1, Classify: send.VerdictOf,
		NewSender: func() (send.Sender, error) { return nil, failure(send.Unreachable)() }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { pool.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	for end := time.Now().Add(5 * time.Second); !strings.Contains(health(), `"queue":"ok"`); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("with worker: %s", health())
		}
	}
	if _, err := store.PauseRoute(t.Context(), autoRoute, nil, send.Verdict{Disposition: send.Overloaded}, "secret detail"); err != nil {
		t.Fatal(err)
	}
	if h := health(); !strings.Contains(h, `"queue":"paused"`) || strings.Contains(h, "secret") {
		t.Errorf("paused: %s", h)
	}
}
