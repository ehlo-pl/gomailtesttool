// Package queuecmd holds the "queue" command and the delivery worker setup it
// shares with "gomailtest serve --queue".
package queuecmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/backends"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/ews"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/gmail"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/jmap"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/msgraph"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/smtp"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// RegisterDBFlag adds --queue-db.
func RegisterDBFlag(cmd *cobra.Command) {
	cmd.PersistentFlags().String("queue-db", "", "Queue database file; empty uses gomailtest/queue.db in the user configuration directory (env: GOMAILTEST_QUEUE_DB)")
}

// RegisterWorkerFlags adds the flags that configure delivery.
func RegisterWorkerFlags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.Int("queue-workers", 4, "Number of messages delivered in parallel, for each server or account (env: GOMAILTEST_QUEUE_WORKERS)")
	f.Duration("queue-retention", 7*24*time.Hour, "Delete sent and failed messages from the queue after this time; 0 = never (env: GOMAILTEST_QUEUE_RETENTION)")
}

// BindEnvs binds the environment variables of all queue flags.
func BindEnvs(v *viper.Viper) {
	for _, key := range []string{"queue-db", "queue-workers", "queue-max-age", "queue-retention"} {
		_ = v.BindEnv(key, "GOMAILTEST_"+strings.ToUpper(strings.ReplaceAll(key, "-", "_")))
	}
}

// Workers deliver the queued messages of all configured backends.
type Workers struct {
	pools map[string]*queue.Pool // by backend
}

// WorkerOptions control NewWorkers.
type WorkerOptions struct {
	Drain        bool // stop when no message is left
	SkipUnusable bool // leave out a backend whose settings do not suit the queue instead of failing
}

// NewWorkers prepares one worker pool for each backend in set. results may be nil.
func NewWorkers(v *viper.Viper, store *queue.Store, set *backends.Set, wo WorkerOptions, results logger.Logger, log *slog.Logger) (*Workers, error) {
	w := &Workers{pools: map[string]*queue.Pool{}}
	var mu sync.Mutex // the pools share one result log
	add := func(backend, route string, open func() (send.Sender, error), classify func(error) send.Verdict) error {
		// Report unusable settings now rather than on the first message.
		probe, err := open()
		if err != nil && wo.SkipUnusable {
			log.Warn("Messages of this backend are not queued", "backend", backend, "error", err)
			return nil
		}
		if err != nil {
			return err
		}
		_ = probe.Close()
		o := queue.PoolOptions{
			Store:     store,
			Route:     route,
			Workers:   v.GetInt("queue-workers"),
			Retention: v.GetDuration("queue-retention"),
			Drain:     wo.Drain,
			NewSender: open,
			Classify:  classify,
			Log:       log,
		}
		if results != nil {
			o.OnEvent = func(e queue.Event) {
				mu.Lock()
				defer mu.Unlock()
				if err := writeResult(results, e); err != nil {
					log.Error("Could not write the delivery log", "error", err)
				}
			}
		}
		pool, err := queue.NewPool(o)
		if err != nil {
			return err
		}
		w.pools[backend] = pool
		log.Info("Delivering queued messages", "route", route, "workers", o.Workers)
		return nil
	}

	if set.SMTP != nil {
		open, err := smtp.NewSessionSenders(set.SMTP, log)
		if err != nil {
			open = func() (send.Sender, error) { return nil, err }
		}
		if err := add(queue.BackendSMTP, smtp.Route(set.SMTP), open, smtp.ClassifySendError); err != nil {
			return nil, err
		}
	}
	if set.Graph != nil {
		if err := add(queue.BackendGraph, msgraph.Route(set.Graph), func() (send.Sender, error) {
			return msgraph.NewQueueSender(set.GraphClient, set.Graph)
		}, send.VerdictOf); err != nil {
			return nil, err
		}
	}
	if set.EWS != nil {
		if err := add(queue.BackendEWS, ews.Route(set.EWS), func() (send.Sender, error) {
			return ews.NewQueueSender(set.EWS)
		}, send.VerdictOf); err != nil {
			return nil, err
		}
	}
	if set.Gmail != nil {
		if err := add(queue.BackendGmail, gmail.Route(set.Gmail), func() (send.Sender, error) {
			return gmail.NewQueueSender(set.GmailService, set.Gmail)
		}, send.VerdictOf); err != nil {
			return nil, err
		}
	}
	if set.JMAP != nil {
		if err := add(queue.BackendJMAP, jmap.Route(set.JMAP), func() (send.Sender, error) {
			return jmap.NewQueueSender(set.JMAP)
		}, send.VerdictOf); err != nil {
			return nil, err
		}
	}
	if len(w.pools) == 0 {
		return nil, errors.New("no mail server configured (set the SMTP*, MSGRAPH*, EWS*, GMAIL* or JMAP* env vars, or use --config)")
	}

	st, err := store.Stats(context.Background())
	if err != nil {
		return nil, err
	}
	for route, n := range st.WaitingByRoute {
		if !w.delivers(route) {
			log.Warn("Queued messages for another server or account are not delivered by this process", "route", route, "messages", n)
		}
	}
	return w, nil
}

func (w *Workers) delivers(route string) bool {
	for _, p := range w.pools {
		if p.Route() == route {
			return true
		}
	}
	return false
}

// Serves reports whether messages of backend are delivered.
func (w *Workers) Serves(backend string) bool { return w.pools[backend] != nil }

// Notify tells the workers of backend that a message was added.
func (w *Workers) Notify(backend string) {
	if p := w.pools[backend]; p != nil {
		p.Notify()
	}
}

// Run delivers messages until ctx is cancelled, or with drain until no
// message is left.
func (w *Workers) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, p := range w.pools {
		wg.Go(func() { p.Run(ctx) })
	}
	wg.Wait()
}

// OpenResultLog opens the delivery log, one row per attempt. It returns nil,
// after a warning, if that fails: deliveries do not depend on it.
func OpenResultLog(log *slog.Logger) logger.Logger {
	l, err := logger.NewLogger(logger.LogFormatCSV, "servetool", "queue")
	if err != nil {
		log.Warn("Could not open the delivery log", "error", err)
		return nil
	}
	return l
}

func writeResult(l logger.Logger, e queue.Event) error {
	if header, err := l.ShouldWriteHeader(); err != nil {
		return err
	} else if header {
		if err := l.WriteHeader([]string{"Queue_ID", "Status", "Route", "From", "To", "Subject", "Message_ID",
			"Attempts", "Queue_Time_ms", "Response", "Error"}); err != nil {
			return err
		}
	}
	m, errText := e.Message, ""
	if e.Err != nil {
		errText = e.Err.Error()
	}
	return l.WriteRow([]string{m.ID, e.Status, m.Route, m.From, strings.Join(m.To, ", "), m.Subject, m.MessageID,
		fmt.Sprint(e.Attempts), fmt.Sprint(time.Since(m.QueuedAt).Milliseconds()), e.Response, errText})
}
