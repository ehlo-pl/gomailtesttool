package msgraph

import (
	"testing"

	"github.com/spf13/viper"
)

func TestQuietFromEnv(t *testing.T) {
	t.Setenv("MSGRAPHQUIET", "true")
	v := viper.New()
	BindEnvs(v)
	if cfg := ConfigFromViper(v); !cfg.Quiet {
		t.Error("MSGRAPHQUIET=true did not set Config.Quiet")
	}
}

func TestApplyQuietConflicts(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{"quiet with verbose", Config{Quiet: true, VerboseMode: true, LogLevel: "INFO"}},
		{"quiet with debug loglevel", Config{Quiet: true, LogLevel: "DEBUG"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg
			if err := applyQuiet(&cfg); err == nil {
				t.Error("expected validation error, got nil")
			}
		})
	}
}

func TestApplyQuietDisabledIsNoop(t *testing.T) {
	cfg := &Config{VerboseMode: true, LogLevel: "DEBUG"}
	if err := applyQuiet(cfg); err != nil {
		t.Errorf("applyQuiet without --quiet returned %v", err)
	}
}

func TestApplyQuietRemoveMessagesRequiresConfirmDelete(t *testing.T) {
	cfg := &Config{Quiet: true, Action: ActionRemoveMessages, LogLevel: "INFO"}
	if err := applyQuiet(cfg); err == nil {
		t.Fatal("expected error for removemessages --quiet without --confirmdelete")
	}
}

func TestOneline(t *testing.T) {
	t.Setenv("MSGRAPHONELINE", "true")
	v := viper.New()
	BindEnvs(v)
	if cfg := ConfigFromViper(v); !cfg.Oneline {
		t.Error("MSGRAPHONELINE=true did not set Config.Oneline")
	}
	for _, cfg := range []Config{
		{Oneline: true, Quiet: true},
		{Oneline: true, VerboseMode: true},
		{Oneline: true, LogLevel: "DEBUG"},
	} {
		if err := applyQuiet(&cfg); err == nil {
			t.Errorf("no error for quiet=%v verbose=%v loglevel=%q", cfg.Quiet, cfg.VerboseMode, cfg.LogLevel)
		}
	}
}
