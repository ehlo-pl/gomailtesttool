package queue

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	"github.com/spf13/cobra"
)

type memoryLog struct{ header, row []string }

func (l *memoryLog) ShouldWriteHeader() (bool, error) { return l.header == nil, nil }
func (l *memoryLog) WriteHeader(c []string) error     { l.header = c; return nil }
func (l *memoryLog) WriteRow(r []string) error        { l.row = r; return nil }
func (l *memoryLog) Close() error                     { return nil }

func TestSendOrQueue(t *testing.T) {
	t.Parallel()
	fail := func(d send.Disposition) error {
		return send.WithVerdict(errors.New("refused"), send.Verdict{Disposition: d})
	}
	tests := []struct {
		name   string
		err    error
		queued bool
		paused bool
	}{
		{"sent", nil, false, false},
		{"deferred", fail(send.Deferred), true, false},
		{"overloaded", fail(send.Overloaded), true, true},
		{"unreachable", fail(send.Unreachable), true, true},
		{"permanent", fail(send.Permanent), false, false},
		{"certificate", fail(send.Setup), false, false},
		{"login", fail(send.Refused), false, false},
		{"unknown outcome", fail(send.Temporary), false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := SendOptions{Mode: ModeAuto, DB: filepath.Join(t.TempDir(), "q.db"), MaxAge: time.Hour}
			log := &memoryLog{}
			m := testMessage(testRoute, "x")
			err := SendOrQueue(t.Context(), o, func() (*Message, error) { return m, nil }, log, nil, func(got *Message, csv logger.Logger) error {
				if got != m {
					t.Error("another message was sent")
				}
				status := "SUCCESS"
				if tt.err != nil {
					status = "FAILURE"
				}
				_ = csv.WriteHeader([]string{"Action", "Status", "Error"})
				_ = csv.WriteRow([]string{"sendmail", status, "e"})
				return tt.err
			})
			if IsQueued(err) != tt.queued || !errors.Is(err, tt.err) {
				t.Fatalf("err = %v", err)
			}
			if slices.Contains(log.row, StatusQueued) != tt.queued || len(log.row) != 3 {
				t.Errorf("log row %v", log.row)
			}
			s := openTest(t, o.DB)
			st, _ := s.Stats(t.Context())
			if (st.Queued == 1) != tt.queued {
				t.Fatalf("stats %+v", st)
			}
			if tt.queued {
				if got := get(t, s, m.ID); got.Attempts != 1 || got.LastError != "refused" {
					t.Errorf("queued message %+v", got)
				}
			}
			if p, _ := s.RoutePause(t.Context(), testRoute); (p != nil) != tt.paused {
				t.Errorf("pause %+v", p)
			}
		})
	}
}

func TestSendOrQueue_ReturnsOriginalErrorIfNotStored(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	for name, o := range map[string]SendOptions{
		"unwritable": {Mode: ModeAuto, DB: t.TempDir()}, // a directory
		"cancelled":  {Mode: ModeAuto, DB: filepath.Join(t.TempDir(), "q.db")},
	} {
		if name == "cancelled" {
			cancel()
		}
		err := SendOrQueue(ctx, o, func() (*Message, error) { return testMessage(testRoute, "x"), nil }, nil, nil,
			func(*Message, logger.Logger) error { return overloadedErr })
		if !errors.Is(err, overloadedErr) || IsQueued(err) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	cancel()
}

func TestSuccessfulSendReopensRoute(t *testing.T) {
	t.Parallel()
	o := SendOptions{Mode: ModeAuto, DB: filepath.Join(t.TempDir(), "q.db")}
	s := openTest(t, o.DB)
	if _, err := s.PauseRoute(t.Context(), testRoute, nil, send.Verdict{Disposition: send.Overloaded}, "452"); err != nil {
		t.Fatal(err)
	}
	if err := SendOrQueue(t.Context(), o, func() (*Message, error) { return testMessage(testRoute, "x"), nil }, nil, nil,
		func(*Message, logger.Logger) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.RoutePause(t.Context(), testRoute); p != nil {
		t.Fatal("route is still paused")
	}
}

func TestModeFlag(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		args []string
		want Mode
		ok   bool
	}{
		{nil, ModeAuto, true},
		{[]string{"--queue"}, ModeAlways, true},
		{[]string{"--queue=off"}, ModeOff, true},
		{[]string{"--queue=false"}, ModeOff, true},
		{[]string{"--queue=true"}, ModeAlways, true},
		{[]string{"--queue=sometimes"}, "", false},
		{[]string{"--queue", "off"}, "", false}, // would mean "always"
	} {
		var got Mode
		cmd := &cobra.Command{Use: "x", SilenceErrors: true, SilenceUsage: true, RunE: func(cmd *cobra.Command, _ []string) (err error) {
			value, _ := cmd.Flags().GetString("queue")
			got, err = ParseMode(value)
			return err
		}}
		RegisterModeFlag(cmd, "X")
		cmd.SetArgs(append([]string{}, tt.args...))
		if err := cmd.Execute(); (err == nil) != tt.ok || tt.ok && got != tt.want {
			t.Errorf("%v: mode %q, err %v", tt.args, got, err)
		}
	}
}
