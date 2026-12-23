//go:build !integration

package imap

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
)

// Two mailboxes can have a message with the same UID.
func TestExportMessages_KeepsEarlierExport(t *testing.T) {
	dir := t.TempDir()
	for _, subject := range []string{"first mailbox", "second mailbox"} {
		port := startMemServer(t)
		appendMsg(t, port, subject, time.Now())
		cfg := NewConfig()
		cfg.Host, cfg.Port, cfg.Username, cfg.Password, cfg.NoStartTLS = "127.0.0.1", port, "dmarc", "secret", true
		cfg.Action, cfg.Subject, cfg.Mailbox, cfg.Count, cfg.ExportDir = ActionExportMessages, "mailbox", "INBOX", 10, dir
		if err := exportMessages(t.Context(), cfg, logger.Discard(), nil); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "export", "*", "*.eml"))
	if len(files) != 2 {
		t.Fatalf("files %v, want 2", files)
	}
	a, _ := os.ReadFile(files[0])
	b, _ := os.ReadFile(files[1])
	if string(a) == string(b) {
		t.Error("one message was overwritten")
	}
}
