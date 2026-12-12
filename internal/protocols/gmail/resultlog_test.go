package gmail

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/wikicontent"
	calendarapi "google.golang.org/api/calendar/v3"
	gmailapi "google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"
)

const (
	googleItems = `{"id":"new-1","raw":"aGVsbG8","emailAddress":"user@example.com","messagesTotal":1,` +
		`"labels":[{"id":"INBOX","name":"INBOX","type":"system"}],"messages":[{"id":"m1"}],` +
		`"items":[{"id":"e1","summary":"Hello"}],` +
		`"calendars":{"colleague@example.com":{"busy":[{"start":"2026-07-20T09:00:00Z","end":"2026-07-20T10:00:00Z"}]}}}`
	googleEmpty = `{}`
	googleError = `{"error":{"code":403,"message":"denied, \"quoted\""}}`
)

// googleServices returns Gmail and Calendar clients of a server answering every
// request with body.
func googleServices(t *testing.T, status int, body string) (*gmailapi.Service, *calendarapi.Service) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	opts := []option.ClientOption{option.WithHTTPClient(server.Client()), option.WithEndpoint(server.URL + "/")}
	mail, err := gmailapi.NewService(context.Background(), opts...)
	if err != nil {
		t.Fatalf("gmail service: %v", err)
	}
	cal, err := calendarapi.NewService(context.Background(), opts...)
	if err != nil {
		t.Fatalf("calendar service: %v", err)
	}
	return mail, cal
}

// checkResultLogs runs an action twice per log format, so the second run
// appends to an existing file, and checks that every row matches the columns.
func checkResultLogs(t *testing.T, action string, run func(logger.Logger)) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
	want := len(resultColumns[action]) + 1 // timestamp
	for _, format := range []logger.LogFormat{logger.LogFormatCSV, logger.LogFormatJSON} {
		var counts []int
		for range 2 {
			l, err := logger.NewLogger(format, "gmailtool", action)
			if err != nil {
				t.Fatalf("NewLogger: %v", err)
			}
			run(l)
			if err := l.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			files, _ := filepath.Glob(filepath.Join(os.TempDir(), "_gmailtool_"+action+"_*"))
			ext := ".csv"
			if format == logger.LogFormatJSON {
				ext = ".jsonl"
			}
			var data []byte
			for _, f := range files {
				if filepath.Ext(f) == ext {
					data, _ = os.ReadFile(f)
				}
			}
			if format == logger.LogFormatCSV {
				records, err := csv.NewReader(strings.NewReader(string(data))).ReadAll() // rejects uneven rows
				if err != nil || len(records) < 2 {
					t.Fatalf("csv: %d records, err %v", len(records), err)
				}
				if got := records[0]; len(got) != want || got[0] != "Timestamp" || got[1] != "Action" {
					t.Fatalf("csv header = %v", got)
				}
				counts = append(counts, len(records)-1)
				continue
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			for _, line := range lines {
				var row map[string]string
				if err := json.Unmarshal([]byte(line), &row); err != nil || len(row) != want {
					t.Fatalf("jsonl line %q: %d fields, want %d (err %v)", line, len(row), want, err)
				}
			}
			counts = append(counts, len(lines))
		}
		if counts[0] == 0 || counts[1] != 2*counts[0] {
			t.Errorf("%s rows after each run = %v", format, counts)
		}
	}
}

func TestResultLogs(t *testing.T) {
	config := NewConfig()
	config.Mailbox = "user@example.com"
	config.To = []string{"colleague@example.com"}
	config.Subject = "Hello"
	config.StartTime = "2026-07-20T08:00:00Z"
	config.EndTime = "2026-07-20T17:00:00Z"
	config.MaxRetries = 0
	config.RetryDelay = 1
	config.ExportDir = t.TempDir()
	ctx := context.Background()

	type run func(*gmailapi.Service, *calendarapi.Service, logger.Logger)
	actions := map[string]run{
		ActionSendMail: func(m *gmailapi.Service, _ *calendarapi.Service, l logger.Logger) {
			_ = SendEmail(ctx, m, config, l)
		},
		ActionSaveDraft: func(m *gmailapi.Service, _ *calendarapi.Service, l logger.Logger) {
			_ = SaveDraft(ctx, m, config, l)
		},
		ActionListFolders: func(m *gmailapi.Service, _ *calendarapi.Service, l logger.Logger) {
			_ = listLabels(ctx, m, config, l)
		},
		ActionListMail: func(m *gmailapi.Service, _ *calendarapi.Service, l logger.Logger) {
			_ = listMailByLabel(ctx, m, config, l)
		},
		ActionExportMessages: func(m *gmailapi.Service, _ *calendarapi.Service, l logger.Logger) {
			_ = exportMessages(ctx, m, config, l)
		},
		ActionDeleteMessages: func(m *gmailapi.Service, _ *calendarapi.Service, l logger.Logger) {
			_ = deleteMessages(ctx, m, config, l)
		},
		ActionGetEvents: func(_ *gmailapi.Service, c *calendarapi.Service, l logger.Logger) {
			_ = listEvents(ctx, c, config, l)
		},
		ActionGetSchedule: func(_ *gmailapi.Service, c *calendarapi.Service, l logger.Logger) {
			_ = getSchedule(ctx, c, config, l)
		},
		ActionFindTimeSlot: func(_ *gmailapi.Service, c *calendarapi.Service, l logger.Logger) {
			_ = findTimeSlot(ctx, c, config, l)
		},
		ActionSendInvite: func(_ *gmailapi.Service, c *calendarapi.Service, l logger.Logger) {
			_ = createInvite(ctx, c, config, l)
		},
		ActionTestAuth: func(m *gmailapi.Service, _ *calendarapi.Service, l logger.Logger) {
			_ = testAuth(ctx, m, config, l)
		},
		// Needs no server: without a credential it logs the failure.
		ActionExportBearerToken: func(_ *gmailapi.Service, _ *calendarapi.Service, l logger.Logger) {
			_ = exportBearerToken(ctx, config, slog.New(slog.DiscardHandler), l)
		},
	}
	if len(actions) != len(resultColumns) {
		t.Fatalf("%d actions tested, %d have columns", len(actions), len(resultColumns))
	}

	responses := []struct {
		name   string
		status int
		body   string
	}{
		{"success", http.StatusOK, googleItems},
		{"no result", http.StatusOK, googleEmpty},
		{"error", http.StatusForbidden, googleError},
	}
	for action, run := range actions {
		for _, response := range responses {
			t.Run(action+"/"+response.name, func(t *testing.T) {
				mail, cal := googleServices(t, response.status, response.body)
				checkResultLogs(t, action, func(l logger.Logger) { run(mail, cal, l) })
			})
		}
	}
}

func TestSendMailLogKeepsBodySourceHistory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
	config := NewConfig()
	config.Mailbox = "user@example.com"
	config.To = []string{"a@example.com"}
	mail, _ := googleServices(t, http.StatusOK, googleItems)
	for _, format := range []logger.LogFormat{logger.LogFormatCSV, logger.LogFormatJSON} {
		title := string(format) + " article"
		config.Subject = wikicontent.SubjectFor(title)
		l, err := logger.NewLogger(format, "gmailtool", ActionSendMail)
		if err != nil {
			t.Fatalf("NewLogger: %v", err)
		}
		if err := SendEmail(context.Background(), mail, config, l); err != nil {
			t.Fatalf("SendEmail: %v", err)
		}
		if err := l.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		history := wikicontent.History{Tool: "gmailtool", Action: ActionSendMail}
		if used := history.UsedTitles(); !used[title] {
			t.Errorf("%s: UsedTitles() = %v, want %q", format, used, title)
		}
	}
}
