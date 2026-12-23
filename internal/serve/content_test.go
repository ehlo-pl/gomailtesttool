//go:build !integration
// +build !integration

package serve

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	msgraphsdk "github.com/microsoftgraph/msgraph-sdk-go"

	"github.com/ehlo-pl/gomailtesttool/internal/protocols/msgraph"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/smtp"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
)

// Content set in the server's own SMTP* and MSGRAPH* settings must not get into
// the messages of API clients.
func TestServerContentDoesNotLeak(t *testing.T) {
	file := filepath.Join(t.TempDir(), "leak.eml")
	if err := os.WriteFile(file, []byte("Subject: LEAK\r\nTo: leak@example.com\r\n\r\nLEAK\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	check := func(name string, m *queue.Message, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if s := string(m.Raw) + m.MessageID + strings.Join(m.To, ","); strings.Contains(strings.ToLower(s), "leak") || strings.Contains(s, "X-Priority") {
			t.Errorf("%s: server settings in the message: %s", name, s)
		}
	}

	sc := baseSmtpConfig()
	sc.BodyHTML, sc.Template, sc.TemplateVars, sc.MessageID, sc.Priority = "<b>LEAK</b>", file, []string{"a=LEAK"}, "leak@example.com", "high"
	sc.RawMessage, sc.RawMessageID = []byte("Subject: LEAK\r\n\r\n"), "leak@x"
	sc.Attachments, sc.InlineAttachments, sc.Headers = []string{file}, []string{file}, []string{"X-Test: LEAK"}
	srv := newTestServer(sc, nil)
	cfg, se := srv.prepareSMTP(smtpSendRequest{To: []string{"to@example.com"}, Subject: "s", Body: "b"})
	if se != nil {
		t.Fatal(se)
	}
	m, err := smtp.BuildQueued(cfg, log)
	check("smtp", m, err)

	gc := baseMsgraphConfig()
	gc.MIMEBase64, gc.Template, gc.TemplateVars, gc.MessageID = file, file, []string{"a=LEAK"}, "leak@example.com"
	gc.AttachmentFiles, gc.InlineAttachmentFiles, gc.Headers = []string{file}, []string{file}, []string{"X-Test: LEAK"}
	srv = newTestServer(nil, gc)
	srv.graphClient = &msgraphsdk.GraphServiceClient{}
	graph, se := srv.prepareMsgraph(msgraphSendRequest{To: []string{"to@example.com"}, Subject: "s", Body: "b"})
	if se != nil {
		t.Fatal(se)
	}
	m, err = msgraph.BuildQueued(graph)
	check("msgraph", m, err)
}

// Gmail with a bearer token needs no mailbox, but the queue does.
func TestAuto_BackendWithoutQueueSendsDirectly(t *testing.T) {
	srv, store := newAutoServer(t)
	srv.queue.Serves = func(string) bool { return false }
	gmailServer, lastRaw := fakeGmail(t)
	srv.gmailBase, srv.gmailSvc = gmailServer.gmailBase, gmailServer.gmailSvc
	srv.gmailBase.Mailbox = ""
	rr := call(srv, "POST", "/gmail/sendmail", `{"to":["to@example.com"],"subject":"Hi","body":"x"}`, "testkey")
	if rr.Code != 200 || !strings.Contains(lastRaw(), "Subject: Hi") {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	if st, err := store.Stats(t.Context()); err != nil || st.Queued+st.Sent != 0 {
		t.Errorf("stats %+v, %v", st, err)
	}
	var sends atomic.Int32
	if code, _ := respond(srv, srv.testRequest("Hi", "key", &sends, func() error { return nil })); code != 503 || sends.Load() != 0 {
		t.Errorf("with a key: %d after %d sends", code, sends.Load())
	}
}
