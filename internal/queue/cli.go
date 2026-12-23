package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/quiet"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

// StatusQueued is the status that a sendmail command writes to its result log
// for a message put in the queue.
const StatusQueued = "QUEUED"

// ExitQueued is the exit code of a sendmail command whose message could not be
// delivered yet and was queued (EX_TEMPFAIL of sysexits.h).
const ExitQueued = 75

// QueuedError is returned by a sendmail command whose message was queued
// because sending it failed.
type QueuedError struct {
	ID    string
	Cause error
}

func (e *QueuedError) Error() string {
	return "not delivered yet, queued as " + e.ID + ": " + e.Cause.Error()
}
func (e *QueuedError) Unwrap() error { return e.Cause }

// OnelineStatus is shown by --oneline instead of FAILURE.
func (e *QueuedError) OnelineStatus() string { return StatusQueued }

// Submit stores m for a sendmail command with --queue=always and reports its
// queue ID on the terminal.
func Submit(ctx context.Context, o SendOptions, m *Message) error {
	store, err := Open(ctx, o.DB)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	if _, err := store.Enqueue(ctx, m, EnqueueOptions{MaxAge: o.MaxAge}); err != nil {
		return err
	}
	fmt.Printf("✓ Message queued for %s\n", m.Route)
	reportQueued(ctx, store, o, m)
	return nil
}

// SendOrQueue runs a sendmail command with --queue=auto. direct sends m, or
// the message it builds itself if m is nil. If the message was certainly not
// accepted because of a temporary problem, m is queued and a *QueuedError is
// returned. In every other case the result is that of direct.
func SendOrQueue(ctx context.Context, o SendOptions, build func() (*Message, error), csv logger.Logger, log *slog.Logger,
	direct func(m *Message, csv logger.Logger) error) error {
	m, err := build()
	if err != nil {
		logger.LogDebug(log, "The message cannot be queued", "error", err)
		return direct(nil, csv)
	}
	held := HoldLog(csv)
	err = direct(m, held.Logger())
	if err == nil {
		held.Release()
		openAfterSuccess(ctx, o, m.Route)
		return nil
	}
	v := send.VerdictOf(err)
	if !v.Disposition.WorthQueueing() || ctx.Err() != nil {
		held.Release()
		return err
	}

	store, openErr := Open(ctx, o.DB)
	if openErr == nil {
		defer func() { _ = store.Close() }()
		openErr = store.EnqueueFailed(ctx, m, EnqueueOptions{MaxAge: o.MaxAge, Failed: err, Verdict: v})
	}
	if openErr != nil {
		held.Release()
		logger.LogWarn(log, "The message could not be queued either", "error", openErr)
		return err
	}
	held.ReleaseQueued(err)
	fmt.Printf("\n⚠ Message NOT delivered yet, but queued for %s\n", m.Route)
	fmt.Printf("  Error:      %v\n", err)
	reportQueued(ctx, store, o, m)
	return &QueuedError{ID: m.ID, Cause: err}
}

// EnqueueFailed stores a message whose direct send failed, as described by
// opts, and pauses its route if the failure concerns all messages.
func (s *Store) EnqueueFailed(ctx context.Context, m *Message, opts EnqueueOptions) error {
	if _, err := s.Enqueue(ctx, m, opts); err != nil {
		return err
	}
	if opts.Verdict.Disposition.ConcernsRoute() {
		// The message is safe; without the pause it is only tried earlier.
		_, _ = s.PauseRoute(ctx, m.Route, nil, opts.Verdict, opts.Failed.Error())
	}
	return nil
}

// openAfterSuccess lets workers continue with a paused route after a direct
// send showed that the server works. It does not create a database.
func openAfterSuccess(ctx context.Context, o SendOptions, route string) {
	path := o.DB
	if path == "" {
		var err error
		if path, err = DefaultPath(); err != nil {
			return
		}
	}
	if _, err := os.Stat(path); err != nil {
		return
	}
	store, err := Open(ctx, path)
	if err != nil {
		return
	}
	defer func() { _ = store.Close() }()
	if p, err := store.RoutePause(ctx, route); err == nil && p != nil {
		_ = store.OpenRoute(ctx, route)
	}
}

// reportQueued prints what the user needs to know about the queued message m.
func reportQueued(ctx context.Context, store *Store, o SendOptions, m *Message) {
	fmt.Printf("  Queue ID:   %s\n", m.ID)
	if m.MessageID != "" {
		fmt.Printf("  Message-ID: <%s>\n", m.MessageID)
	}
	if n, oldest, err := store.Waiting(ctx, m.Route); err == nil && n > 0 {
		fmt.Printf("  Waiting:    %d message(s) for this server, the oldest for %s\n", n, max(0, time.Since(oldest)).Round(time.Second))
	}
	seen, err := store.LastWorker(ctx, m.Route)
	if err == nil && !seen.IsZero() && time.Since(seen) < WorkerTimeout {
		fmt.Println("  Worker:     active, it delivers the message")
	} else {
		command := "gomailtest queue run"
		if o.DB != "" {
			command += ` --queue-db "` + o.DB + `"`
		}
		fmt.Printf("  Worker:     NONE active for this server. To deliver the message run:\n              %s\n", command)
		fmt.Println("              with the settings of this server and account in environment variables or --config")
	}
	quiet.Row(m.ID)
}

// HeldLog keeps the result log rows of a direct send until it is known whether
// the message is queued.
type HeldLog struct {
	next    logger.Logger
	columns []string
	rows    [][]string
}

// HoldLog holds the rows written to l, which may be nil.
func HoldLog(l logger.Logger) *HeldLog { return &HeldLog{next: l} }

// Logger returns the logger to write to: nil if the original one is.
func (h *HeldLog) Logger() logger.Logger {
	if h.next == nil {
		return nil
	}
	return h
}

// ShouldWriteHeader always asks for the header, to learn the columns.
func (h *HeldLog) ShouldWriteHeader() (bool, error) { return h.columns == nil, nil }

// WriteHeader passes the header on only if the log needs one.
func (h *HeldLog) WriteHeader(columns []string) error {
	h.columns = columns
	needed, err := h.next.ShouldWriteHeader()
	if err != nil || !needed {
		return err
	}
	return h.next.WriteHeader(columns)
}

// WriteRow holds row.
func (h *HeldLog) WriteRow(row []string) error {
	h.rows = append(h.rows, slices.Clone(row))
	return nil
}

// Close does nothing; the owner closes the original log.
func (h *HeldLog) Close() error { return nil }

// Release writes the held rows unchanged.
func (h *HeldLog) Release() {
	if h.next == nil {
		return
	}
	for _, row := range h.rows {
		if err := h.next.WriteRow(row); err != nil {
			slog.Warn("Could not write the result log row", "error", err)
		}
	}
	h.rows = nil
}

// ReleaseQueued writes the held rows with status QUEUED. The error stays in
// its column, or follows the status in logs without one.
func (h *HeldLog) ReleaseQueued(cause error) {
	status := StatusQueued
	if !slices.Contains(h.columns, "Error") {
		status += ": " + cause.Error()
	}
	if i := slices.Index(h.columns, "Status"); i >= 0 {
		for _, row := range h.rows {
			if i < len(row) {
				row[i] = status
			}
		}
	}
	h.Release()
}

// IsQueued reports whether err says that the message was queued.
func IsQueued(err error) bool {
	var queued *QueuedError
	return errors.As(err, &queued)
}
