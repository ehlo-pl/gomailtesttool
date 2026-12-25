package msgraph

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/wikicontent"
	authentication "github.com/microsoft/kiota-abstractions-go/authentication"
	nethttplibrary "github.com/microsoft/kiota-http-go"
	kiotajson "github.com/microsoft/kiota-serialization-json-go"
	msgraphsdk "github.com/microsoftgraph/msgraph-sdk-go"
)

const (
	graphItems = `{"id":"new-1","value":[{"id":"item-1","subject":"Hello","displayName":"Inbox","availabilityView":"02",` +
		`"start":{"dateTime":"2026-07-20T09:00:00","timeZone":"UTC"},"end":{"dateTime":"2026-07-20T10:00:00","timeZone":"UTC"}}]}`
	graphEmpty = `{"value":[]}`
	graphError = `{"error":{"code":"ErrorAccessDenied","message":"denied, \"quoted\""}}`
)

func graphClient(t *testing.T, status int, body string) *msgraphsdk.GraphServiceClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	adapter, err := nethttplibrary.NewNetHttpRequestAdapterWithParseNodeFactoryAndSerializationWriterFactoryAndHttpClient(
		&authentication.AnonymousAuthenticationProvider{}, kiotajson.NewJsonParseNodeFactory(), nil, server.Client())
	if err != nil {
		t.Fatalf("adapter: %v", err)
	}
	adapter.SetBaseUrl(server.URL + "/v1.0")
	return msgraphsdk.NewGraphServiceClient(adapter)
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
			l, err := logger.NewLogger(format, "msgraphtool", action)
			if err != nil {
				t.Fatalf("NewLogger: %v", err)
			}
			run(l)
			if err := l.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			files, _ := filepath.Glob(filepath.Join(os.TempDir(), "_msgraphtool_"+action+"_*"))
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
	const mailbox, other = "user@example.com", "colleague@example.com"
	config := NewConfig()
	config.Mailbox = mailbox
	config.MaxRetries = 0
	config.RetryDelay = time.Millisecond
	config.ExportDir = t.TempDir()
	config.ConfirmDelete = true
	ctx := context.Background()

	actions := map[string]func(*msgraphsdk.GraphServiceClient, logger.Logger){
		ActionGetEvents: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = listEvents(ctx, c, mailbox, 5, config, l)
		},
		ActionSendMail: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = SendEmail(ctx, c, mailbox, []string{other}, nil, nil, "s", "b", "", nil, config, l)
		},
		ActionSaveDraft: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = SaveDraft(ctx, c, mailbox, []string{other}, nil, nil, "s", "b", "", nil, config, l)
		},
		ActionSendInvite: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = createInvite(ctx, c, mailbox, "s", "", "", config, l)
		},
		ActionRespondMeeting: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = respondMeeting(ctx, c, mailbox, "event-1", "accept", "", true, config, l)
		},
		ActionListFolders: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = listMailFolders(ctx, c, mailbox, config, l)
		},
		ActionListMail: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = listMailInFolder(ctx, c, mailbox, "inbox", 5, config, l)
		},
		ActionGetSchedule: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = getSchedule(ctx, c, mailbox, other, config, l)
		},
		ActionFindTimeSlot: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = findTimeSlot(ctx, c, mailbox, other, config, l)
		},
		ActionExportInbox: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = exportInbox(ctx, c, mailbox, 5, config, l)
		},
		ActionSearchAndExport: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = searchAndExport(ctx, c, mailbox, "<id@example.com>", config, l)
		},
		ActionExportMessages: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = exportMessages(ctx, c, mailbox, "", "Hello", "", 5, config, l)
		},
		ActionRemoveMessages: func(c *msgraphsdk.GraphServiceClient, l logger.Logger) {
			_ = removeMessages(ctx, c, mailbox, "", "Hello", "", 5, config, l, strings.NewReader("y\n"), io.Discard, io.Discard)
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
		{"success", http.StatusOK, graphItems},
		{"no result", http.StatusOK, graphEmpty},
		{"error", http.StatusForbidden, graphError},
	}
	for action, run := range actions {
		for _, response := range responses {
			t.Run(action+"/"+response.name, func(t *testing.T) {
				client := graphClient(t, response.status, response.body)
				checkResultLogs(t, action, func(l logger.Logger) { run(client, l) })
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
	for _, format := range []logger.LogFormat{logger.LogFormatCSV, logger.LogFormatJSON} {
		title := string(format) + " article"
		l, err := logger.NewLogger(format, "msgraphtool", ActionSendMail)
		if err != nil {
			t.Fatalf("NewLogger: %v", err)
		}
		client := graphClient(t, http.StatusOK, graphEmpty)
		if err := SendEmail(context.Background(), client, "user@example.com", []string{"a@example.com"}, nil, nil,
			wikicontent.SubjectFor(title), "b", "", nil, config, l); err != nil {
			t.Fatalf("SendEmail: %v", err)
		}
		if err := l.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		history := wikicontent.History{Tool: "msgraphtool", Action: ActionSendMail}
		if used := history.UsedTitles(); !used[title] {
			t.Errorf("%s: UsedTitles() = %v, want %q", format, used, title)
		}
	}
}
