package ews

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
)

func createItemReply(class, code string) string {
	return soapOK(`<m:CreateItemResponse><m:ResponseMessages><m:CreateItemResponseMessage ResponseClass="` + class + `"><m:MessageText>text</m:MessageText><m:ResponseCode>` +
		code + `</m:ResponseCode></m:CreateItemResponseMessage></m:ResponseMessages></m:CreateItemResponse>`)
}

func queueConfig(f *fakeEWS) *Config {
	cfg := f.config()
	cfg.Action, cfg.EWSPath = ActionSendMail, "/EWS/Exchange.asmx"
	cfg.To, cfg.Subject, cfg.Body = []string{"b@example.com"}, "Żółć & co", "hello"
	return cfg
}

func TestQueue_SendsSameRequestAsDirect(t *testing.T) {
	f := newFakeEWS(t)
	f.on("CreateItem", func(string) string { return createItemReply("Success", "NoError") })
	cfg := queueConfig(f)
	file := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(file, []byte("attached"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.AttachmentFiles, cfg.SaveToSent = []string{file}, true
	if err := PrepareConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if err := sendMail(t.Context(), cfg, nil, nil); err != nil {
		t.Fatal(err)
	}
	m, err := BuildQueued(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(file) // the queue must not need the file any more
	sender, err := NewQueueSender(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Send(t.Context(), send.Message{Raw: m.Raw}); err != nil {
		t.Fatal(err)
	}
	got := f.bodies()
	if len(got) != 2 || got[0] != got[1] || !strings.Contains(got[1], "note.txt") || !strings.Contains(got[1], "SendAndSaveCopy") {
		t.Fatalf("requests differ: %q", got)
	}
	if strings.Contains(string(m.Raw), cfg.Password) {
		t.Fatal("stored message contains the password")
	}
}

func TestQueueSender_ResponseCodes(t *testing.T) {
	for code, want := range map[string]send.Disposition{
		"ErrorInvalidRecipients":       send.Permanent,
		"ErrorMailboxStoreUnavailable": send.Temporary,
		"ErrorServerBusy":              send.Overloaded,
	} {
		f := newFakeEWS(t)
		f.on("CreateItem", func(string) string { return createItemReply("Error", code) })
		sender, err := NewQueueSender(queueConfig(f))
		if err != nil {
			t.Fatal(err)
		}
		_, err = sender.Send(t.Context(), send.Message{Raw: []byte("<m:CreateItem/>")})
		if err == nil || send.VerdictOf(err).Disposition != want {
			t.Errorf("%s: %+v (%v), want %v", code, send.VerdictOf(err), err, want)
		}
	}
}

func TestQueueSender_HTTPStatus(t *testing.T) {
	busy := soapOK(`<s:Fault><faultcode>a:ErrorServerBusy</faultcode><faultstring>The server cannot service this request right now.</faultstring>
<detail><t:MessageXml><t:Value Name="BackOffMilliseconds">12000</t:Value></t:MessageXml></detail></s:Fault>`)
	tests := []struct {
		name   string
		status int
		body   string
		want   send.Verdict
	}{
		{"login refused", 401, "", send.Verdict{Disposition: send.Refused}},
		{"throttled", 500, busy, send.Verdict{Disposition: send.Overloaded, RetryAfter: 12 * time.Second}},
		{"other fault", 500, soapOK(`<s:Fault><faultstring>oops</faultstring></s:Fault>`), send.Verdict{}},
		{"gateway", 502, "<html>", send.Verdict{}},
	}
	for _, tt := range tests {
		f := newFakeEWS(t)
		f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tt.status)
			_, _ = io.WriteString(w, tt.body)
		})
		sender, err := NewQueueSender(queueConfig(f))
		if err != nil {
			t.Fatal(err)
		}
		_, err = sender.Send(t.Context(), send.Message{Raw: []byte("<m:CreateItem/>")})
		if err == nil || send.VerdictOf(err) != tt.want {
			t.Errorf("%s: %+v (%v), want %+v", tt.name, send.VerdictOf(err), err, tt.want)
		}
	}
}

func TestValidate_QueueNeedsNoPassword(t *testing.T) {
	cfg := NewConfig()
	cfg.Action, cfg.Host, cfg.Username, cfg.To = ActionSendMail, "mail.example.com", "a@example.com", []string{"b@example.com"}
	if err := validateConfiguration(cfg); err == nil {
		t.Fatal("direct send without password was accepted")
	}
	cfg.Queue.Mode = queue.ModeAlways
	if err := validateConfiguration(cfg); err != nil {
		t.Fatal(err)
	}
}

func TestDirectSend_Verdicts(t *testing.T) {
	for code, want := range map[string]send.Disposition{
		"ErrorServerBusy":              send.Overloaded,
		"ErrorMailboxStoreUnavailable": send.Temporary,
		"ErrorInvalidRecipients":       send.Permanent,
	} {
		f := newFakeEWS(t)
		f.on("CreateItem", func(string) string { return createItemReply("Error", code) })
		if err := sendMail(t.Context(), queueConfig(f), nil, nil); err == nil || send.VerdictOf(err).Disposition != want {
			t.Errorf("%s: %+v (%v), want %v", code, send.VerdictOf(err), err, want)
		}
	}
	for status, want := range map[int]send.Disposition{401: send.Refused, 503: send.Overloaded, 502: send.Temporary} {
		f := newFakeEWS(t)
		f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		if err := sendMail(t.Context(), queueConfig(f), nil, nil); err == nil || send.VerdictOf(err).Disposition != want {
			t.Errorf("%d: %+v (%v), want %v", status, send.VerdictOf(err), err, want)
		}
	}
	// A wrong certificate is not a passing problem, a stopped server may be.
	f := newFakeEWS(t)
	cfg := queueConfig(f)
	cfg.SkipVerify = false
	if err := sendMail(t.Context(), cfg, nil, nil); send.VerdictOf(err).Disposition != send.Setup {
		t.Errorf("certificate: %+v (%v)", send.VerdictOf(err), err)
	}
	f.srv.Close()
	if err := sendMail(t.Context(), cfg, nil, nil); send.VerdictOf(err).Disposition != send.Unreachable {
		t.Errorf("stopped server: %+v (%v)", send.VerdictOf(err), err)
	}
}
