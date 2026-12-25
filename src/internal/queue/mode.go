package queue

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// Mode says when messages are queued.
type Mode string

const (
	// ModeOff never queues. It is also the zero value.
	ModeOff Mode = "off"
	// ModeAuto sends directly and queues a message only if it was certainly not
	// accepted because of a temporary problem.
	ModeAuto Mode = "auto"
	// ModeAlways queues every message.
	ModeAlways Mode = "always"
)

// ParseMode reads a --queue value. Boolean values stand for always and off.
func ParseMode(value string) (Mode, error) {
	switch v := strings.ToLower(strings.TrimSpace(value)); v {
	case "auto", "always", "off":
		return Mode(v), nil
	case "true", "1", "yes", "on":
		return ModeAlways, nil
	case "false", "0", "no":
		return ModeOff, nil
	}
	return ModeOff, fmt.Errorf("invalid --queue value %q (must be one of: auto, always, off)", value)
}

const modeHelp = "auto = send at once, and queue the message only if it was certainly not accepted because of a temporary problem (server overloaded, throttled or unreachable); always (also plain --queue) = queue every message; off = never queue"

// RegisterModeFlag adds --queue. env is its environment variable.
func RegisterModeFlag(cmd *cobra.Command, env string) {
	cmd.Flags().String("queue", string(ModeAuto), modeHelp+" (env: "+env+")")
	cmd.Flags().Lookup("queue").NoOptDefVal = string(ModeAlways)
	// "--queue off" would mean "--queue=always" followed by an argument.
	check := cmd.Args
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 && cmd.Flags().Changed("queue") {
			if _, err := ParseMode(args[0]); err == nil {
				return fmt.Errorf("write --queue=%s, with an equals sign", args[0])
			}
		}
		if check != nil {
			return check(cmd, args)
		}
		return nil
	}
}

// RegisterMaxAgeFlag adds --queue-max-age.
func RegisterMaxAgeFlag(cmd *cobra.Command) {
	cmd.Flags().Duration("queue-max-age", 24*time.Hour, "Give up on a queued message that could not be delivered for this long; 0 = never (env: GOMAILTEST_QUEUE_MAX_AGE)")
}

// RegisterSendFlags adds the queue flags of a sendmail command. env is the
// environment variable of --queue.
func RegisterSendFlags(cmd *cobra.Command, env string) {
	RegisterModeFlag(cmd, env)
	RegisterMaxAgeFlag(cmd)
	cmd.Flags().String("queue-db", "", "Queue database file; empty uses gomailtest/queue.db in the user configuration directory (env: GOMAILTEST_QUEUE_DB)")
}

// SendOptions are the queue settings of a sendmail command. The zero value
// does not queue.
type SendOptions struct {
	Mode   Mode
	DB     string // database file; empty means the default location
	MaxAge time.Duration

	err error
}

// SendOptionsFrom reads the values of the flags added by RegisterSendFlags.
func SendOptionsFrom(v *viper.Viper) SendOptions {
	o := SendOptions{DB: v.GetString("queue-db"), MaxAge: v.GetDuration("queue-max-age")}
	if value := v.GetString("queue"); value != "" { // empty for commands without the flag
		o.Mode, o.err = ParseMode(value)
	}
	return o
}

// Validate reports an invalid setting.
func (o SendOptions) Validate() error {
	if o.err != nil {
		return o.err
	}
	if o.MaxAge < 0 {
		return fmt.Errorf("--queue-max-age must not be negative")
	}
	return nil
}
