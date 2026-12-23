package queuecmd

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ehlo-pl/gomailtesttool/internal/queue"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewCmd()
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestManageCommands(t *testing.T) {
	db := filepath.Join(t.TempDir(), "q.db")
	t.Setenv("GOMAILTEST_QUEUE_DB", db)
	store, err := queue.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	id, err := store.Enqueue(t.Context(), &queue.Message{Route: "mail.test:25", From: "a@test", To: []string{"b@test"},
		Subject: "bad\x1b[31m", Raw: []byte("x")}, 0)
	if err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{{"list"}, {"list", "--state", "queued"}, {"show", id}, {"retry", id}} {
		out, err := run(t, args...)
		if err != nil || !strings.Contains(out, id) || strings.Contains(out, "\x1b") {
			t.Errorf("%v: %q %v", args, out, err)
		}
	}
	if out, err := run(t, "purge", "--state", "sent"); err != nil || !strings.Contains(out, "Deleted 0") {
		t.Errorf("purge: %q %v", out, err)
	}
	for _, args := range [][]string{{"purge"}, {"purge", "--state", "queued"}, {"list", "--state", "x"}, {"show", "nope"}} {
		if _, err := run(t, args...); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
	t.Setenv("SMTPHOST", "")
	if _, err := run(t, "run"); err == nil || !strings.Contains(err.Error(), "SMTPHOST") {
		t.Errorf("run without a server: %v", err)
	}
}
