// Package queue is a persistent queue of outgoing messages in a SQLite
// database (pure Go driver, no CGO), and the worker pool that delivers them.
//
// Several processes may use one database at the same time: "gomailtest serve",
// "gomailtest queue run" and "gomailtest smtp sendmail --queue". A message is
// claimed atomically, so only one worker sends it.
package queue

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

//go:embed schema.sql
var schemaV1 string

//go:embed schema_v2.sql
var schemaV2 string

// migrations[i] brings the database from version i to i+1.
var migrations = []string{schemaV1, schemaV2}

// Backends that can queue messages.
const (
	BackendSMTP  = "smtp"
	BackendGraph = "msgraph"
	BackendEWS   = "ews"
	BackendGmail = "gmail"
	BackendJMAP  = "jmap"
)

// State is the delivery state of a message.
type State string

// Message states.
const (
	StateQueued  State = "queued"
	StateSending State = "sending"
	StateSent    State = "sent"
	StateFailed  State = "failed"
)

var (
	// ErrFull is returned by Enqueue when the queue holds the maximum number of messages.
	ErrFull = errors.New("queue is full")
	// ErrNotFound is returned when no message has the given id.
	ErrNotFound = errors.New("message not found in the queue")
	// ErrKeyReused is returned by Enqueue when the idempotency key belongs to a
	// different request.
	ErrKeyReused = errors.New("idempotency key was already used for a different message")
	// ErrLeaseLost is returned when another worker has taken over the message.
	ErrLeaseLost = errors.New("message is no longer claimed by this worker")
)

// Message is one queued message.
type Message struct {
	ID            string
	Backend       string
	Route         string // server and account the message must go through; see the Route function of each protocol
	From          string
	To            []string // all recipients: to, cc and bcc
	Subject       string
	MessageID     string
	Raw           []byte // the message in the format its backend submits; only filled by Claim
	State         State
	Attempts      int
	CreatedAt     time.Time
	QueuedAt      time.Time
	NextAttemptAt time.Time
	LastError     string
	Response      string
	FinishedAt    time.Time // zero until sent or failed
	ExpiresAt     time.Time // give up after this time; zero = never

	lease string // set while the message is claimed
	trial bool   // the message tests whether a paused route works again
}

// Store is the queue database.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// DefaultPath is the database used when none is configured.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("no default location for the queue database, set --queue-db: %w", err)
	}
	return filepath.Join(dir, "gomailtest", "queue.db"), nil
}

// Open opens the database at path, or at DefaultPath if path is empty, and
// creates it if needed.
func Open(ctx context.Context, path string) (*Store, error) {
	if path == "" {
		var err error
		if path, err = DefaultPath(); err != nil {
			return nil, err
		}
	}
	if strings.Contains(path, "?") {
		return nil, fmt.Errorf("queue database path %q must not contain '?'", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create queue directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open queue database: %w", err)
	}
	_ = f.Close()

	// synchronous=NORMAL: a power failure can undo the latest claims and
	// results, which at worst sends a message again. See execDurable for
	// accepted messages.
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)"+
		"&_pragma=synchronous(NORMAL)&_pragma=secure_delete(FAST)&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("open queue database: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: time.Now}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("queue database %s: %w", path, err)
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var v int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if v > len(migrations) {
		return fmt.Errorf("schema version %d is newer than supported %d; upgrade gomailtest", v, len(migrations))
	}
	if v == len(migrations) {
		return nil
	}
	for ; v < len(migrations); v++ {
		if _, err := tx.ExecContext(ctx, migrations[v]); err != nil {
			return fmt.Errorf("apply schema v%d: %w", v+1, err)
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", v)); err != nil {
		return err
	}
	return tx.Commit()
}

// inTx runs f in a write transaction.
func (s *Store) inTx(ctx context.Context, f func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// execDurable runs a statement whose result survives a power failure once it
// returns.
func (s *Store) execDurable(ctx context.Context, query string, args ...any) (sql.Result, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "PRAGMA synchronous = FULL"); err != nil {
		return nil, err
	}
	// If this fails, later statements are only slower.
	defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA synchronous = NORMAL") }()
	return conn.ExecContext(ctx, query, args...)
}

// EnqueueOptions control Enqueue.
type EnqueueOptions struct {
	Limit  int           // ErrFull if this many messages are unfinished; 0 = unlimited
	MaxAge time.Duration // give up on the message after this time; 0 = never

	// Failed describes a direct send that failed just before: it counts as the
	// first attempt.
	Failed  error
	Verdict send.Verdict // what Failed means

	// Key makes a repeated request return the message of the first one.
	// Hash identifies the content of the request.
	Key, Hash string
	// Claim stores the message as being sent by the caller, who must then
	// report the result with MarkSent, Fail or Defer.
	Claim bool
}

// Enqueue stores m, sets m.ID and returns nil. The message is durable once
// Enqueue returns. If opts.Key is known, nothing is stored and the message of
// the first request is returned.
func (s *Store) Enqueue(ctx context.Context, m *Message, opts EnqueueOptions) (earlier *Message, err error) {
	if m.Route == "" || len(m.Raw) == 0 {
		return nil, errors.New("queue: route and message are required")
	}
	to, err := json.Marshal(m.To)
	if err != nil {
		return nil, err
	}
	now := s.now()
	next, expires, state, lease := now, int64(0), StateQueued, ""
	attempts, lastError := 0, ""
	if opts.MaxAge > 0 {
		expires = now.Add(opts.MaxAge).UnixMilli()
	}
	if opts.Failed != nil {
		attempts, lastError = 1, opts.Failed.Error()
		if !opts.Verdict.Disposition.ConcernsRoute() {
			next = now.Add(wait(retryDelay(1), opts.Verdict.RetryAfter))
		}
	}
	if opts.Claim {
		state, lease, next = StateSending, rand.Text(), now.Add(leaseTime)
	}
	id := strings.ToLower(rand.Text())
	res, err := s.execDurable(ctx, `
		INSERT INTO messages(id, backend, route, env_from, env_to, subject, message_id, raw, state, attempts, last_error,
		                     lease_owner, created_at, queued_at, next_attempt_at, expires_at, idem_key, idem_hash)
		SELECT ?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?
		WHERE (? <= 0 OR (SELECT COUNT(*) FROM messages WHERE state IN ('queued','sending')) < ?)
		  AND NOT EXISTS (SELECT 1 FROM messages WHERE idem_key <> '' AND idem_key = ?)`,
		id, m.Backend, m.Route, m.From, string(to), m.Subject, m.MessageID, m.Raw, state, attempts, lastError,
		lease, now.UnixMilli(), now.UnixMilli(), next.UnixMilli(), expires, opts.Key, opts.Hash,
		opts.Limit, opts.Limit, opts.Key)
	if err != nil {
		return nil, fmt.Errorf("store message: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		earlier, err := s.ByKey(ctx, opts.Key, opts.Hash)
		if err == nil && earlier == nil {
			err = ErrFull
		}
		return earlier, err
	}
	m.ID, m.lease, m.Attempts = id, lease, attempts
	return nil, nil
}

// ByKey returns the message stored with an idempotency key, or nil. It returns
// ErrKeyReused if the key belongs to a request with another hash.
func (s *Store) ByKey(ctx context.Context, key, hash string) (*Message, error) {
	if key == "" {
		return nil, nil
	}
	var stored string
	m, err := scan(s.db.QueryRowContext(ctx, `SELECT `+columns+`, idem_hash FROM messages WHERE idem_key = ?`, key), &stored)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("look up idempotency key: %w", err)
	case stored != hash:
		return nil, ErrKeyReused
	}
	return m, nil
}

// Defer returns a claimed message to the queue after a failed attempt: v
// decides when it is due and whether its route is paused.
func (s *Store) Defer(ctx context.Context, m *Message, v send.Verdict, cause error) error {
	at := s.now()
	if v.Disposition.ConcernsRoute() {
		if _, err := s.PauseRoute(ctx, m.Route, m, v, cause.Error()); err != nil {
			return err
		}
	} else {
		at = at.Add(wait(retryDelay(m.Attempts+1), v.RetryAfter))
	}
	return s.Retry(ctx, m, at, cause.Error())
}

const columns = `id, backend, route, env_from, env_to, subject, message_id, state, attempts,
	created_at, queued_at, next_attempt_at, last_error, response, finished_at, expires_at`

func scan(row interface{ Scan(...any) error }, extra ...any) (*Message, error) {
	var (
		m                               Message
		to                              string
		created, queued, next, finished int64
		expires                         int64
	)
	dest := append([]any{&m.ID, &m.Backend, &m.Route, &m.From, &to, &m.Subject, &m.MessageID, &m.State,
		&m.Attempts, &created, &queued, &next, &m.LastError, &m.Response, &finished, &expires}, extra...)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(to), &m.To); err != nil {
		return nil, fmt.Errorf("recipients of message %s: %w", m.ID, err)
	}
	m.CreatedAt, m.QueuedAt, m.NextAttemptAt = time.UnixMilli(created), time.UnixMilli(queued), time.UnixMilli(next)
	if finished != 0 {
		m.FinishedAt = time.UnixMilli(finished)
	}
	if expires != 0 {
		m.ExpiresAt = time.UnixMilli(expires)
	}
	return &m, nil
}

// Claim takes the next due message of route for the length of lease. It
// returns nil if there is none, or if the route is paused. A message whose
// lease ran out, because its worker died, is due again; that lost try counts
// as an attempt.
func (s *Store) Claim(ctx context.Context, route string, lease time.Duration) (*Message, error) {
	now := s.now()
	owner := rand.Text()
	var (
		m   *Message
		raw []byte
	)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var pausedUntil, trialUntil int64
		err := tx.QueryRowContext(ctx, `SELECT paused_until, probe_until FROM paused_routes WHERE route = ?`, route).Scan(&pausedUntil, &trialUntil)
		paused := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if paused && max(pausedUntil, trialUntil) > now.UnixMilli() {
			return nil
		}
		m, err = scan(tx.QueryRowContext(ctx, `
			UPDATE messages
			SET attempts = attempts + (state = 'sending'), state = 'sending', lease_owner = ?, next_attempt_at = ?
			WHERE seq = (SELECT seq FROM messages
			             WHERE state IN ('queued','sending') AND route = ? AND next_attempt_at <= ?
			             ORDER BY next_attempt_at, seq LIMIT 1)
			RETURNING `+columns+`, raw`,
			owner, now.Add(lease).UnixMilli(), route, now.UnixMilli()), &raw)
		if errors.Is(err, sql.ErrNoRows) {
			m = nil
			return nil
		}
		if err != nil {
			return err
		}
		m.Raw, m.lease, m.trial = raw, owner, paused
		if paused {
			_, err = tx.ExecContext(ctx, `UPDATE paused_routes SET probe_until = ?, probe_owner = ? WHERE route = ?`,
				now.Add(lease).UnixMilli(), owner, route)
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("claim message: %w", err)
	}
	return m, nil
}

// finishClaim runs an update that applies only while m is still claimed.
func (s *Store) finishClaim(ctx context.Context, m *Message, set string, args ...any) error {
	args = append(args, m.ID, m.lease)
	res, err := s.db.ExecContext(ctx,
		`UPDATE messages SET lease_owner = '', `+set+` WHERE id = ? AND state = 'sending' AND lease_owner = ?`, args...)
	if err != nil {
		return fmt.Errorf("update message %s: %w", m.ID, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrLeaseLost
	}
	return nil
}

// MarkSent records the delivery and removes the message content.
func (s *Store) MarkSent(ctx context.Context, m *Message, response string) error {
	return s.finishClaim(ctx, m,
		`state = 'sent', attempts = attempts + 1, raw = NULL, last_error = '', response = ?, finished_at = ?`,
		response, s.now().UnixMilli())
}

// Retry returns m to the queue after a failed attempt.
func (s *Store) Retry(ctx context.Context, m *Message, at time.Time, reason string) error {
	return s.finishClaim(ctx, m,
		`state = 'queued', attempts = attempts + 1, next_attempt_at = ?, last_error = ?`, at.UnixMilli(), reason)
}

// Release returns m to the queue without counting an attempt. It is due at once.
func (s *Store) Release(ctx context.Context, m *Message, reason string) error {
	return s.finishClaim(ctx, m,
		`state = 'queued', next_attempt_at = ?, last_error = CASE WHEN ? = '' THEN last_error ELSE ? END`,
		s.now().UnixMilli(), reason, reason)
}

// Fail gives up on m. The content is kept so that Requeue can send it again.
func (s *Store) Fail(ctx context.Context, m *Message, reason string) error {
	return s.finishClaim(ctx, m,
		`state = 'failed', attempts = attempts + 1, last_error = ?, finished_at = ?`, reason, s.now().UnixMilli())
}

// Expire gives up on the unfinished messages of all routes whose time is over,
// and returns them. Messages being sent are left to their worker.
func (s *Store) Expire(ctx context.Context) ([]*Message, error) {
	now := s.now().UnixMilli()
	rows, err := s.db.QueryContext(ctx, `
		UPDATE messages
		SET state = 'failed', finished_at = ?, lease_owner = '',
		    last_error = CASE WHEN last_error = '' THEN 'expired' ELSE 'expired; last error: ' || last_error END
		WHERE state IN ('queued','sending') AND expires_at > 0 AND expires_at <= ?
		  AND (state = 'queued' OR next_attempt_at <= ?)
		RETURNING `+columns, now, now, now)
	if err != nil {
		return nil, fmt.Errorf("expire messages: %w", err)
	}
	return collect(rows)
}

func collect(rows *sql.Rows) ([]*Message, error) {
	defer func() { _ = rows.Close() }()
	var out []*Message
	for rows.Next() {
		m, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Get returns a message, without its content, by queue id or Message-ID.
func (s *Store) Get(ctx context.Context, id string) (*Message, error) {
	id = strings.Trim(strings.TrimSpace(id), "<>")
	if id == "" { // most API messages have no Message-ID
		return nil, ErrNotFound
	}
	m, err := scan(s.db.QueryRowContext(ctx,
		`SELECT `+columns+` FROM messages WHERE id = ? OR message_id = ? ORDER BY seq DESC LIMIT 1`,
		strings.ToLower(id), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return m, err
}

// List returns the newest messages, without content. An empty state matches all.
func (s *Store) List(ctx context.Context, state State, limit int) ([]*Message, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+columns+` FROM messages WHERE ? = '' OR state = ? ORDER BY seq DESC LIMIT ?`, state, state, limit)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	return collect(rows)
}

// RecentFailures returns the messages that failed last.
func (s *Store) RecentFailures(ctx context.Context, limit int) ([]*Message, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+columns+` FROM messages WHERE state = 'failed' ORDER BY finished_at DESC, seq DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list failures: %w", err)
	}
	return collect(rows)
}

// Stats summarises the queue.
type Stats struct {
	Queued, Sending, Sent, Failed int
	OldestQueued                  time.Time      // zero if nothing is waiting
	WaitingByRoute                map[string]int // queued and sending messages
}

// Stats counts the messages.
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	st := Stats{WaitingByRoute: map[string]int{}}
	rows, err := s.db.QueryContext(ctx, `SELECT state, route, COUNT(*), MIN(queued_at) FROM messages GROUP BY state, route`)
	if err != nil {
		return st, fmt.Errorf("count messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			state  State
			route  string
			n      int
			oldest int64
		)
		if err := rows.Scan(&state, &route, &n, &oldest); err != nil {
			return st, err
		}
		switch state {
		case StateQueued:
			st.Queued += n
			st.WaitingByRoute[route] += n
			if t := time.UnixMilli(oldest); st.OldestQueued.IsZero() || t.Before(st.OldestQueued) {
				st.OldestQueued = t
			}
		case StateSending:
			st.Sending += n
			st.WaitingByRoute[route] += n
		case StateSent:
			st.Sent += n
		case StateFailed:
			st.Failed += n
		}
	}
	return st, rows.Err()
}

// due counts the claimable messages of route, up to limit.
func (s *Store) due(ctx context.Context, route string, limit int) (int, error) {
	var n int
	now := s.now().UnixMilli()
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM (SELECT 1 FROM messages
		WHERE state IN ('queued','sending') AND route = ? AND next_attempt_at <= ?
		  AND NOT EXISTS (SELECT 1 FROM paused_routes p WHERE p.route = messages.route AND max(p.paused_until, p.probe_until) > ?)
		LIMIT ?)`,
		route, now, now, limit).Scan(&n)
	return n, err
}

// pending counts the unfinished messages of route.
func (s *Store) pending(ctx context.Context, route string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM messages WHERE state IN ('queued','sending') AND route = ?`, route).Scan(&n)
	return n, err
}

// Requeue puts a failed message back in the queue, or makes a waiting one due
// at once. It gets its original maximum age again, and a pause of its route
// ends.
func (s *Store) Requeue(ctx context.Context, id string) (*Message, error) {
	m, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	now := s.now().UnixMilli()
	res, err := s.execDurable(ctx, `
		UPDATE messages SET state = 'queued', attempts = 0, next_attempt_at = ?, finished_at = 0,
			expires_at = CASE WHEN expires_at = 0 THEN 0 ELSE ? + expires_at - queued_at END, queued_at = ?
		WHERE id = ? AND state IN ('queued','failed') AND raw IS NOT NULL`, now, now, now, m.ID)
	if err != nil {
		return nil, fmt.Errorf("requeue message %s: %w", m.ID, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, fmt.Errorf("message %s is %s and cannot be retried", m.ID, m.State)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE paused_routes SET paused_until = ? WHERE route = ? AND paused_until > ?`, now, m.Route, now); err != nil {
		return nil, fmt.Errorf("end the pause of %s: %w", m.Route, err)
	}
	return m, nil
}

// Purge deletes finished messages (state sent or failed, or both if empty)
// that finished before cutoff, and returns how many.
func (s *Store) Purge(ctx context.Context, state State, cutoff time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM messages
		WHERE state IN ('sent','failed') AND (? = '' OR state = ?) AND finished_at < ?`,
		state, state, cutoff.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("purge messages: %w", err)
	}
	return res.RowsAffected()
}
