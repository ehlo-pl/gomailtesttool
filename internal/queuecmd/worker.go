// Package queuecmd holds the "queue" command and the delivery worker setup it
// shares with "gomailtest serve --queue".
package queuecmd

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/bootstrap"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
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
	f.Int("queue-workers", 4, "Number of parallel SMTP connections that deliver queued messages (env: GOMAILTEST_QUEUE_WORKERS)")
	f.Duration("queue-max-age", 24*time.Hour, "Give up on a message that could not be delivered for this long; 0 = never (env: GOMAILTEST_QUEUE_MAX_AGE)")
	f.Duration("queue-retention", 7*24*time.Hour, "Delete sent and failed messages from the queue after this time; 0 = never (env: GOMAILTEST_QUEUE_RETENTION)")
}

// BindEnvs binds the environment variables of all queue flags.
func BindEnvs(v *viper.Viper) {
	for _, key := range []string{"queue-db", "queue-workers", "queue-max-age", "queue-retention"} {
		_ = v.BindEnv(key, "GOMAILTEST_"+strings.ToUpper(strings.ReplaceAll(key, "-", "_")))
	}
}

// LoadSMTPConfig reads the SMTP settings from the SMTP* environment variables,
// with defaults from the "smtp" section of the config file, if any.
func LoadSMTPConfig(configPath string) (*smtp.Config, error) {
	v := viper.New()
	smtp.BindEnvs(v)
	if err := bootstrap.LoadConfigFileSection(v, configPath, "smtp"); err != nil {
		return nil, err
	}
	config := smtp.ConfigFromViper(v)
	config.Action = smtp.ActionSendMail
	return config, nil
}

// NewPool returns the workers that deliver queued messages through the server
// of smtpConfig. results may be nil.
func NewPool(v *viper.Viper, store *queue.Store, smtpConfig *smtp.Config, drain bool, results logger.Logger, log *slog.Logger) (*queue.Pool, error) {
	open, err := smtp.NewSessionSenders(smtpConfig, log)
	if err != nil {
		return nil, err
	}
	o := queue.PoolOptions{
		Store:     store,
		Route:     smtp.Route(smtpConfig),
		Workers:   v.GetInt("queue-workers"),
		MaxAge:    v.GetDuration("queue-max-age"),
		Retention: v.GetDuration("queue-retention"),
		Drain:     drain,
		NewSender: open,
		Classify:  smtp.ClassifySendError,
		Log:       log,
	}
	if results != nil {
		o.OnEvent = func(e queue.Event) {
			if err := writeResult(results, e); err != nil {
				log.Error("Could not write the delivery log", "error", err)
			}
		}
	}
	return queue.NewPool(o)
}

// OpenResultLog opens the delivery log, one row per attempt. It returns nil,
// after a warning, if that fails: deliveries do not depend on it.
func OpenResultLog(log *slog.Logger) logger.Logger {
	l, err := logger.NewLogger(logger.LogFormatCSV, "servetool", "smtp-queue")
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
