package msgraph

import (
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestSendInvite_FailureIsAnError(t *testing.T) {
	cfg := NewConfig()
	if err := createInvite(t.Context(), graphClient(t, http.StatusForbidden, graphError), "a@example.com", "s", "", "", cfg, nil); err == nil {
		t.Error("no error although Graph refused the event")
	}
}

func TestSchedule_UnreadableCalendarIsAnError(t *testing.T) {
	const body = `{"value":[{"scheduleId":"typo@example.com","availabilityView":"","scheduleItems":[],` +
		`"error":{"responseCode":"ErrorMailRecipientNotFound","message":"no such mailbox"}}]}`
	cfg := NewConfig()
	cfg.MaxRetries, cfg.Duration, cfg.Count = 0, 30, 3
	client := graphClient(t, http.StatusOK, body)
	for name, err := range map[string]error{
		"findtimeslot": findTimeSlot(t.Context(), client, "a@example.com", "typo@example.com", cfg, nil),
		"getschedule":  getSchedule(t.Context(), client, "a@example.com", "typo@example.com", cfg, nil),
	} {
		if err == nil || !strings.Contains(err.Error(), "no such mailbox") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A message to oneself is in the inbox and in Sent Items with one Message-ID.
func TestExportMessages_SameMessageID(t *testing.T) {
	client := newFakeGraph(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/$value") {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "Subject: Hello\r\n\r\n"+r.URL.Path)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"value":[{"id":"inbox-1","subject":"Hello","internetMessageId":"<same@example.com>"},`+
			`{"id":"sent-1","subject":"Hello","internetMessageId":"<same@example.com>"}]}`)
	})
	cfg := NewConfig()
	cfg.MaxRetries, cfg.ExportDir = 0, t.TempDir()
	if err := exportMessages(t.Context(), client, "a@example.com", "", "Hello", "", 5, cfg, nil); err != nil {
		t.Fatal(err)
	}
	if files, _ := filepath.Glob(filepath.Join(cfg.ExportDir, "export", "*", "*.eml")); len(files) != 2 {
		t.Errorf("files %v, want 2", files)
	}
}
