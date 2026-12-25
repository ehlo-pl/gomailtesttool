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

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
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
	cfg.Queue.DB = filepath.Join(dir, "q.db")
	if err := enqueueMail(t.Context(), cfg, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(attachment); err != nil {
		t.Fatal(err)
	}

	store, err := queue.Open(t.Context(), cfg.Queue.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	m, err := store.Claim(t.Context(), "user@mail.test:25", time.Minute)
	if err != nil || m == nil || len(m.To) != 2 || !strings.Contains(string(m.Raw), "note.txt") {
		t.Fatalf("message %+v, err %v", m, err)
	}
	files, _ := filepath.Glob(cfg.Queue.DB + "*")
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
	if err := validateQueue(&Config{Queue: queue.SendOptions{Mode: queue.ModeAlways}, UseMX: true}); err == nil {
		t.Fatal("--queue --use-mx was accepted")
	}
}

func TestSendMail_Verdicts(t *testing.T) {
	tests := []struct {
		name, verb, answer string
		want               send.Disposition
	}{
		{"greylisted", "RCPT", "450 4.7.1 try later", send.Deferred},
		{"mailbox full", "RCPT", "452 4.2.2 full", send.Deferred},
		{"too many recipients", "RCPT", "452 Too many recipients", send.Deferred},
		{"out of memory", "MAIL", "452 4.3.1 out of memory", send.Overloaded},
		{"refused after the content", ".", "451 4.3.0 later", send.Overloaded},
		{"closing", "EHLO", "421 too busy", send.Overloaded},
		{"unknown user", "RCPT", "550 no", send.Permanent},
		{"login refused", "AUTH", "535 5.7.8 no", send.Refused},
		{"login not possible now", "AUTH", "454 4.7.0 later", send.Overloaded},
		{"lost before the content", "EHLO", "close", send.Unreachable},
		{"lost at the sender", "MAIL", "close", send.Unreachable},
		{"lost at the recipient", "RCPT", "close", send.Unreachable},
		{"lost before the 354 reply", "DATA", "close", send.Unreachable},
		{"lost after the content", ".", "close", send.Temporary},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, _ := scriptedSMTP(t, func(verb string, _ int) string {
				if verb == tt.verb {
					return tt.answer
				}
				return ""
			})
			cfg.Action, cfg.From, cfg.To = ActionSendMail, "a@test", []string{"b@test"}
			if tt.verb == "AUTH" {
				cfg.Username, cfg.Password, cfg.NoStartTLS = "u", "p", true
			}
			if err := SendMail(t.Context(), cfg, nil, nil); err == nil || send.VerdictOf(err).Disposition != tt.want {
				t.Fatalf("%+v (%v), want %v", send.VerdictOf(err), err, tt.want)
			}
		})
	}
}
