package queuecmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/backends"
	"github.com/ehlo-pl/gomailtesttool/internal/common/bootstrap"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// NewCmd returns the "queue" command.
func NewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "queue",
		Short: "Deliver and manage queued messages",
		Long: `Deliver and manage the messages stored by 'gomailtest <protocol> sendmail --queue' and
'gomailtest serve --queue'. All of them must use the same --queue-db.`,
	}
	RegisterDBFlag(cmd)
	cmd.AddCommand(newRunCmd(), newListCmd(), newShowCmd(), newRetryCmd(), newPurgeCmd())
	return cmd
}

// settings resolves flags, environment variables and the config file.
func settings(cmd *cobra.Command) (*viper.Viper, error) {
	v := viper.New()
	_ = v.BindPFlags(cmd.Flags())
	_ = v.BindPFlags(cmd.InheritedFlags())
	BindEnvs(v)
	return v, bootstrap.LoadConfigFile(v, v.GetString("config"))
}

// withStore runs f with the open queue database.
func withStore(cmd *cobra.Command, f func(ctx context.Context, v *viper.Viper, s *queue.Store) error) error {
	v, err := settings(cmd)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	store, err := queue.Open(ctx, v.GetString("queue-db"))
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	return f(ctx, v, store)
}

func newRunCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Deliver queued messages until interrupted",
		Long: `Deliver queued messages through every configured mail server or API. Settings come from
the SMTP*, MSGRAPH*, EWS*, GMAIL* and JMAP* environment variables or the "smtp", "msgraph",
"ews", "gmail" and "jmap" sections of --config, the same settings that 'gomailtest serve' uses.

Only messages queued for those servers and accounts are delivered. It is not needed while
'gomailtest serve --queue' runs with the same database and settings, but does no harm.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withStore(cmd, func(ctx context.Context, v *viper.Viper, store *queue.Store) error {
				log := logger.SetupLogger(false, "INFO")
				set, err := backends.Load(ctx, v.GetString("config"), log, func(p backends.Problem) {
					if !p.Unset {
						log.Warn("Queued messages of this backend are not delivered: "+p.Reason, "backend", p.Backend, "error", p.Err)
					}
				})
				if err != nil {
					return err
				}
				results := OpenResultLog(log)
				if results != nil {
					defer func() { _ = results.Close() }()
				}
				workers, err := NewWorkers(v, store, set, WorkerOptions{Drain: v.GetBool("drain")}, results, log)
				if err != nil {
					return err
				}
				workers.Run(ctx)
				return nil
			})
		},
	}
	RegisterWorkerFlags(cmd)
	cmd.Flags().Bool("drain", false, "Exit when no message for these servers and accounts is left, including those waiting for a retry")
	return cmd
}

func newListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List messages, newest first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withStore(cmd, func(ctx context.Context, v *viper.Viper, store *queue.Store) error {
				state, err := parseState(v.GetString("state"), queue.StateQueued, queue.StateSending, queue.StateSent, queue.StateFailed)
				if err != nil {
					return err
				}
				if v.GetInt("limit") < 1 {
					return errors.New("--limit must be at least 1")
				}
				messages, err := store.List(ctx, state, v.GetInt("limit"))
				if err != nil {
					return err
				}
				stats, err := store.Stats(ctx)
				if err != nil {
					return err
				}
				if err := printList(cmd.OutOrStdout(), messages, stats); err != nil {
					return err
				}
				pauses, err := store.Pauses(ctx)
				if err != nil {
					return err
				}
				for _, p := range pauses {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Paused: %s, next try %s: %s\n", p.Route, stamp(p.Until), plain(p.Reason))
				}
				return nil
			})
		},
	}
	cmd.Flags().String("state", "", "Only messages in this state: queued, sending, sent, failed")
	cmd.Flags().Int("limit", 50, "Maximum number of messages to list")
	return cmd
}

func printList(out io.Writer, messages []*queue.Message, st queue.Stats) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	if len(messages) > 0 {
		_, _ = fmt.Fprintln(w, "ID\tSTATE\tATTEMPTS\tCREATED\tROUTE\tTO\tSUBJECT")
	}
	for _, m := range messages {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\t%s\n", m.ID, m.State, m.Attempts, stamp(m.CreatedAt), m.Route,
			plain(strings.Join(m.To, ",")), plain(m.Subject))
	}
	_, _ = fmt.Fprintf(w, "%d queued, %d sending, %d sent, %d failed\n", st.Queued, st.Sending, st.Sent, st.Failed)
	return w.Flush()
}

// plain keeps message or server text from breaking the output.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r >= 0x7f && r < 0xa0 {
			return ' '
		}
		return r
	}, s)
}

func stamp(t time.Time) string { return t.Local().Format("2006-01-02 15:04:05") }

func newShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Show the delivery state of a message, by queue ID or Message-ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withStore(cmd, func(ctx context.Context, _ *viper.Viper, store *queue.Store) error {
				m, err := store.Get(ctx, args[0])
				if err != nil {
					return err
				}
				w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
				line := func(name, value string) {
					if value != "" {
						_, _ = fmt.Fprintf(w, "%s:\t%s\n", name, plain(value))
					}
				}
				line("ID", m.ID)
				line("State", string(m.State))
				line("Attempts", fmt.Sprint(m.Attempts))
				line("Route", m.Route)
				line("From", m.From)
				line("Recipients", strings.Join(m.To, ", "))
				line("Subject", m.Subject)
				line("Message-ID", m.MessageID)
				line("Created", stamp(m.CreatedAt))
				if m.State == queue.StateQueued && !m.ExpiresAt.IsZero() {
					line("Gives up", stamp(m.ExpiresAt))
				}
				if m.State == queue.StateQueued {
					line("Next attempt", stamp(m.NextAttemptAt))
				}
				if !m.FinishedAt.IsZero() {
					line("Finished", stamp(m.FinishedAt))
				}
				line("Response", m.Response)
				line("Last error", m.LastError)
				return w.Flush()
			})
		},
	}
}

func newRetryCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "retry <id>",
		Short: "Queue a failed message again, or send a waiting one now, even if its server is paused",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withStore(cmd, func(ctx context.Context, _ *viper.Viper, store *queue.Store) error {
				m, err := store.Requeue(ctx, args[0])
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "Message %s queued again for %s\n", m.ID, m.Route)
				return err
			})
		},
	}
}

func newPurgeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "purge --state sent|failed",
		Short: "Delete sent or failed messages from the queue",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withStore(cmd, func(ctx context.Context, v *viper.Viper, store *queue.Store) error {
				state, err := parseState(v.GetString("state"), queue.StateSent, queue.StateFailed)
				if err != nil {
					return err
				}
				if state == "" {
					return errors.New("--state is required: sent or failed")
				}
				// A minute ahead also covers messages finished just now.
				n, err := store.Purge(ctx, state, time.Now().Add(time.Minute))
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "Deleted %d %s message(s)\n", n, state)
				return err
			})
		},
	}
	cmd.Flags().String("state", "", "Which messages to delete: sent or failed (required)")
	return cmd
}

// parseState accepts an empty value and the given states.
func parseState(value string, valid ...queue.State) (queue.State, error) {
	state := queue.State(strings.ToLower(strings.TrimSpace(value)))
	if state == "" {
		return "", nil
	}
	names := make([]string, len(valid))
	for i, s := range valid {
		if s == state {
			return state, nil
		}
		names[i] = string(s)
	}
	return "", fmt.Errorf("invalid --state %q (must be one of: %s)", value, strings.Join(names, ", "))
}
