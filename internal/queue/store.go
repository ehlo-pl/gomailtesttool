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

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

//go:embed schema.sql
var schema string

const schemaVersion = 1

// BackendSMTP is the only backend with queue support so far.
const BackendSMTP = "smtp"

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
	// ErrLeaseLost is returned when another worker has taken over the message.
	ErrLeaseLost = errors.New("message is no longer claimed by this worker")
)

// Message is one queued message.
type Message struct {
	ID            string
	Backend       string
	Route         string // server the message must go through; see smtp.Route
	From          string
	To            []string // all envelope recipients: to, cc and bcc
	Subject       string
	MessageID     string
	Raw           []byte // only filled by Claim
	State         State
	Attempts      int
	CreatedAt     time.Time
	QueuedAt      time.Time
	NextAttemptAt time.Time
	LastError     string
	Response      string
	FinishedAt    time.Time // zero until sent or failed

	lease string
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
	if v > schemaVersion {
		return fmt.Errorf("schema version %d is newer than supported %d; upgrade gomailtest", v, schemaVersion)
	}
	if v == schemaVersion {
		return nil
	}
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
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

// Enqueue stores m and returns its id. The message is durable once Enqueue
// returns. With limit > 0 it returns ErrFull if that many messages are
// already waiting or being sent.
func (s *Store) Enqueue(ctx context.Context, m *Message, limit int) (string, error) {
	if m.Route == "" || m.From == "" || len(m.To) == 0 || len(m.Raw) == 0 {
		return "", errors.New("queue: route, sender, recipients and message are required")
	}
	to, err := json.Marshal(m.To)
	if err != nil {
		return "", err
	}
	id := strings.ToLower(rand.Text())
	now := s.now().UnixMilli()
	res, err := s.execDurable(ctx, `
		INSERT INTO messages(id, backend, route, env_from, env_to, subject, message_id, raw, state,
		                     created_at, queued_at, next_attempt_at)
		SELECT ?,?,?,?,?,?,?,?,?,?,?,?
		WHERE ? <= 0 OR (SELECT COUNT(*) FROM messages WHERE state IN ('queued','sending')) < ?`,
		id, m.Backend, m.Route, m.From, string(to), m.Subject, m.MessageID, m.Raw, StateQueued,
		now, now, now, limit, limit)
	if err != nil {
		return "", fmt.Errorf("store message: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return "", err
	} else if n == 0 {
		return "", ErrFull
	}
	return id, nil
}

const columns = `id, backend, route, env_from, env_to, subject, message_id, state, attempts,
	created_at, queued_at, next_attempt_at, last_error, response, finished_at`

func scan(row interface{ Scan(...any) error }, extra ...any) (*Message, error) {
	var (
		m                               Message
		to                              string
		created, queued, next, finished int64
	)
	dest := append([]any{&m.ID, &m.Backend, &m.Route, &m.From, &to, &m.Subject, &m.MessageID, &m.State,
		&m.Attempts, &created, &queued, &next, &m.LastError, &m.Response, &finished}, extra...)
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
	return &m, nil
}

// Claim takes the next due message of route for the length of lease. It
// returns nil if there is none. A message whose lease ran out, because its
// worker died, is due again; that lost try counts as an attempt.
func (s *Store) Claim(ctx context.Context, route string, lease time.Duration) (*Message, error) {
	now := s.now()
	owner := rand.Text()
	var raw []byte
	m, err := scan(s.db.QueryRowContext(ctx, `
		UPDATE messages
		SET attempts = attempts + (state = 'sending'), state = 'sending', lease_owner = ?, next_attempt_at = ?
		WHERE seq = (SELECT seq FROM messages
		             WHERE state IN ('queued','sending') AND route = ? AND next_attempt_at <= ?
		             ORDER BY next_attempt_at, seq LIMIT 1)
		RETURNING `+columns+`, raw`,
		owner, now.Add(lease).UnixMilli(), route, now.UnixMilli()), &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim message: %w", err)
	}
	m.Raw, m.lease = raw, owner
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

// Expire fails the waiting messages of route that were queued before cutoff
// and returns them.
func (s *Store) Expire(ctx context.Context, route string, cutoff time.Time) ([]*Message, error) {
	rows, err := s.db.QueryContext(ctx, `
		UPDATE messages
		SET state = 'failed', finished_at = ?,
		    last_error = CASE WHEN last_error = '' THEN 'expired' ELSE 'expired; last error: ' || last_error END
		WHERE state = 'queued' AND route = ? AND queued_at < ?
		RETURNING `+columns, s.now().UnixMilli(), route, cutoff.UnixMilli())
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
	m, err := scan(s.db.QueryRowContext(ctx,
		`SELECT `+columns+` FROM messages WHERE id = ? OR message_id = ? ORDER BY seq DESC LIMIT 1`,
		strings.ToLower(id), strings.Trim(id, "<>")))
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
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM (SELECT 1 FROM messages
		WHERE state IN ('queued','sending') AND route = ? AND next_attempt_at <= ? LIMIT ?)`,
		route, s.now().UnixMilli(), limit).Scan(&n)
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
// at once.
func (s *Store) Requeue(ctx context.Context, id string) (*Message, error) {
	m, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	now := s.now().UnixMilli()
	res, err := s.execDurable(ctx, `
		UPDATE messages SET state = 'queued', attempts = 0, queued_at = ?, next_attempt_at = ?, finished_at = 0
		WHERE id = ? AND state IN ('queued','failed') AND raw IS NOT NULL`, now, now, m.ID)
	if err != nil {
		return nil, fmt.Errorf("requeue message %s: %w", m.ID, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, fmt.Errorf("message %s is %s and cannot be retried", m.ID, m.State)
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
