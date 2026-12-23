//go:build !integration
// +build !integration

package smtp

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/queue"
)

func TestEnqueueMail_KeepsAttachmentAndCredentialsOut(t *testing.T) {
	dir := t.TempDir()
	attachment := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(attachment, []byte("attached"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := NewConfig()
	cfg.Action, cfg.Host, cfg.Port = ActionSendMail, "mail.test", 25
	cfg.From, cfg.To, cfg.Bcc = "a@test", []string{"b@test"}, []string{"c@test"}
	cfg.Username, cfg.Password = "user", "TopSecretPassword"
	cfg.Attachments = []string{attachment}
	cfg.QueueDB = filepath.Join(dir, "q.db")
	if err := enqueueMail(t.Context(), cfg, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(attachment); err != nil {
		t.Fatal(err)
	}

	store, err := queue.Open(t.Context(), cfg.QueueDB)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	m, err := store.Claim(t.Context(), "mail.test:25", time.Minute)
	if err != nil || m == nil || len(m.To) != 2 || !strings.Contains(string(m.Raw), "note.txt") {
		t.Fatalf("message %+v, err %v", m, err)
	}
	files, _ := filepath.Glob(cfg.QueueDB + "*")
	for _, f := range files {
		if data, _ := os.ReadFile(f); bytes.Contains(data, []byte(cfg.Password)) {
			t.Fatalf("%s contains the password", f)
		}
	}
}

func TestBuildQueued_AddsMissingMessageID(t *testing.T) {
	cfg := NewConfig()
	cfg.Host, cfg.From, cfg.To = "mail.test", "a@test", []string{"b@test"}
	cfg.RawMessage = []byte("Subject: x\r\n\r\nbody\r\n")
	m, err := BuildQueued(cfg, nil)
	if err != nil || m.MessageID == "" || !strings.Contains(string(m.Raw), "Message-ID: <"+m.MessageID+">\r\n") {
		t.Fatalf("message %+v, err %v", m, err)
	}
}

func TestValidateQueue_RejectsUseMX(t *testing.T) {
	if err := validateQueue(&Config{Queue: true, UseMX: true}); err == nil {
		t.Fatal("--queue --use-mx was accepted")
	}
}
