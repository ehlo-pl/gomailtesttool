package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

// maxRetryAfter limits a wait that a server asks for.
const maxRetryAfter = 64 * time.Minute

// backoff is a wait that doubles from first to last.
type backoff struct{ first, last time.Duration }

var (
	overloadBackoff = backoff{time.Minute, 16 * time.Minute}   // the server is there but overloaded
	outageBackoff   = backoff{time.Second, 1024 * time.Second} // no connection
	// Refused login or access. Common lockout policies allow 5 to 10 failed
	// logins in 30 minutes.
	refusedBackoff = backoff{15 * time.Minute, time.Hour}
)

func routeBackoff(d send.Disposition) (kind string, b backoff) {
	switch d {
	case send.Overloaded:
		return "overloaded", overloadBackoff
	case send.Refused:
		return "refused", refusedBackoff
	}
	return "unavailable", outageBackoff
}

// jitter adds up to 10% so that many clients do not return at the same moment.
func jitter(d time.Duration) time.Duration {
	return d + time.Duration(rand.Float64()*float64(d)/10)
}

// wait returns d with jitter, or what the server asked for if that is longer.
func wait(d, retryAfter time.Duration) time.Duration {
	return max(jitter(d), min(retryAfter, maxRetryAfter))
}

// Pause describes a route that does not accept messages at the moment.
type Pause struct {
	Route  string
	Until  time.Time // next try; in the past while a try is due or running
	Reason string
}

// PauseRoute stops all deliveries to route, in every process, after a failure
// that v classifies as concerning the route. The pause doubles each time the
// trial message at its end fails too. m is the message that failed, or nil.
// Failures of messages that were under way when the pause began do not extend
// it.
func (s *Store) PauseRoute(ctx context.Context, route string, m *Message, v send.Verdict, reason string) (time.Time, error) {
	kind, b := routeBackoff(v.Disposition)
	now := s.now()
	var until time.Time
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var (
			oldKind, owner string
			ms, oldUntil   int64
		)
		err := tx.QueryRowContext(ctx, `SELECT kind, pause_ms, paused_until, probe_owner FROM paused_routes WHERE route = ?`, route).
			Scan(&oldKind, &ms, &oldUntil, &owner)
		pause := b.first
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case owner == "" || m == nil || owner != m.lease:
			until = time.UnixMilli(oldUntil)
			return nil
		case oldKind == kind:
			pause = min(2*time.Duration(ms)*time.Millisecond, b.last)
		}
		until = now.Add(wait(pause, v.RetryAfter))
		_, err = tx.ExecContext(ctx, `
			INSERT INTO paused_routes(route, kind, pause_ms, paused_until, reason) VALUES(?,?,?,?,?)
			ON CONFLICT(route) DO UPDATE SET kind = excluded.kind, pause_ms = excluded.pause_ms,
				paused_until = excluded.paused_until, reason = excluded.reason, probe_until = 0, probe_owner = ''`,
			route, kind, pause.Milliseconds(), until.UnixMilli(), reason)
		return err
	})
	if err != nil {
		return until, fmt.Errorf("pause route %s: %w", route, err)
	}
	return until, nil
}

// OpenRoute ends the pause of route.
func (s *Store) OpenRoute(ctx context.Context, route string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM paused_routes WHERE route = ?`, route); err != nil {
		return fmt.Errorf("open route %s: %w", route, err)
	}
	return nil
}

// endTrial gives up the trial of m without a result, so that another message
// can be tried at once.
func (s *Store) endTrial(ctx context.Context, m *Message) error {
	_, err := s.db.ExecContext(ctx, `UPDATE paused_routes SET probe_until = 0, probe_owner = '' WHERE route = ? AND probe_owner = ?`, m.Route, m.lease)
	return err
}

// RoutePause returns the pause of route, or nil. A route counts as paused
// until a message got through.
func (s *Store) RoutePause(ctx context.Context, route string) (*Pause, error) {
	p, until := Pause{Route: route}, int64(0)
	err := s.db.QueryRowContext(ctx, `SELECT paused_until, reason FROM paused_routes WHERE route = ?`, route).Scan(&until, &p.Reason)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read route %s: %w", route, err)
	}
	p.Until = time.UnixMilli(until)
	return &p, nil
}

// Pauses lists the paused routes.
func (s *Store) Pauses(ctx context.Context) ([]Pause, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT route, paused_until, reason FROM paused_routes ORDER BY route`)
	if err != nil {
		return nil, fmt.Errorf("read paused routes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Pause
	for rows.Next() {
		var (
			p     Pause
			until int64
		)
		if err := rows.Scan(&p.Route, &until, &p.Reason); err != nil {
			return nil, err
		}
		p.Until = time.UnixMilli(until)
		out = append(out, p)
	}
	return out, rows.Err()
}

// WorkerTimeout is the time without a sign of life after which a route counts
// as having no worker.
const WorkerTimeout = time.Minute

// workerSeen records that a worker looks after route.
func (s *Store) workerSeen(ctx context.Context, route string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO workers(route, seen_at) VALUES(?,?)
		ON CONFLICT(route) DO UPDATE SET seen_at = excluded.seen_at`, route, s.now().UnixMilli())
	return err
}

// workerGone withdraws the sign of life when a worker stops. Another worker of
// the same route renews it shortly.
func (s *Store) workerGone(ctx context.Context, route string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM workers WHERE route = ?`, route)
	return err
}

// LastWorker returns when a worker was last active for route, or for any route
// if it is empty. The time is zero if there was none.
func (s *Store) LastWorker(ctx context.Context, route string) (time.Time, error) {
	var seen int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seen_at), 0) FROM workers WHERE ? = '' OR route = ?`, route, route).Scan(&seen)
	if err != nil || seen == 0 {
		return time.Time{}, err
	}
	return time.UnixMilli(seen), nil
}

// Waiting returns the number of unfinished messages of route and since when
// the oldest one waits.
func (s *Store) Waiting(ctx context.Context, route string) (n int, oldest time.Time, err error) {
	var ms int64
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MIN(queued_at), 0) FROM messages
		WHERE state IN ('queued','sending') AND route = ?`, route).Scan(&n, &ms)
	if ms != 0 {
		oldest = time.UnixMilli(ms)
	}
	return n, oldest, err
}
