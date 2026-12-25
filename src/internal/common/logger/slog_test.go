package logger

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestLogErrorParameters(t *testing.T) {
	clear := errors.New("authentication failed: 535")
	cases := []struct {
		name     string
		level    slog.Level
		err      error
		wantHost bool
	}{
		{"clear cause", slog.LevelInfo, clear, false},
		{"clear cause, debug", slog.LevelDebug, clear, true},
		{"unknown cause", slog.LevelInfo, errors.New("odd"), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			l := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: c.level}))
			LogError(l, "Failed", "host", "mail.example.com", "error", c.err)
			if !strings.Contains(out.String(), c.err.Error()) {
				t.Errorf("error text missing: %s", out.String())
			}
			if has := strings.Contains(out.String(), "host="); has != c.wantHost {
				t.Errorf("host shown = %v, want %v: %s", has, c.wantHost, out.String())
			}
		})
	}
	LogError(nil, "no logger", "error", clear) // must not panic
}
