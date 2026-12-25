package ews

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

func TestImpersonation(t *testing.T) {
	for name, tt := range map[string]struct {
		mailbox string
		hint    bool
		want    string
	}{
		"other mailbox": {"Target+1@contoso.com", false, "<t:SmtpAddress>Target+1@contoso.com</t:SmtpAddress>"},
		"own mailbox":   {"USER@contoso.com", false, ""},
		"hint":          {"target@contoso.com", true, ""},
		"none":          {"", false, ""},
	} {
		f := newFakeEWS(t)
		cfg := f.config()
		cfg.Mailbox, cfg.MailboxIsHint = tt.mailbox, tt.hint
		if err := Verify(t.Context(), cfg); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		request := f.requests[0]
		if got := strings.Contains(request, "ExchangeImpersonation"); got != (tt.want != "") || !strings.Contains(request, tt.want) {
			t.Errorf("%s: request %s", name, request)
		}
		if header, body := strings.Index(request, "ExchangeImpersonation"), strings.Index(request, "<soap:Body>"); header > body {
			t.Errorf("%s: impersonation is not in the header", name)
		}
	}
}

func TestImpersonation_InvalidMailbox(t *testing.T) {
	cfg := newFakeEWS(t).config()
	cfg.Mailbox = "no address"
	if err := PrepareConfig(cfg); err == nil {
		t.Error("invalid mailbox was accepted")
	}
}

func TestImpersonation_Refused(t *testing.T) {
	f := newFakeEWS(t)
	f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, soapOK(`<s:Fault><faultcode>a:ErrorImpersonateUserDenied</faultcode><faultstring>denied</faultstring></s:Fault>`))
	})
	cfg := queueConfig(f)
	cfg.Mailbox = "target@contoso.com"
	err := sendMail(t.Context(), cfg, nil, nil)
	if send.VerdictOf(err).Disposition != send.Refused || !strings.Contains(err.Error(), "ApplicationImpersonation") {
		t.Errorf("%v, verdict %+v", err, send.VerdictOf(err))
	}
}

// A message for one mailbox must not be delivered by a worker for another.
func TestImpersonation_Queue(t *testing.T) {
	cfg := &Config{Host: "Mail.Test", Port: 443, Username: `C\svc`, To: []string{"b@example.com"}, Subject: "s", Body: "b"}
	own := Route(cfg)
	cfg.Mailbox = "Target@Contoso.com"
	if got, want := Route(cfg), `ews:c\svc@mail.test:443/target@contoso.com`; got != want || own == got {
		t.Errorf("Route() = %s, want %s", got, want)
	}
	if m, err := BuildQueued(cfg, nil); err != nil || m.From != cfg.Mailbox {
		t.Errorf("%+v, %v", m, err)
	}
}

func TestFreeBusy_DoesNotImpersonate(t *testing.T) {
	f := newFakeEWS(t)
	f.on("GetUserAvailability", func(string) string { return soapOK("") })
	cfg := f.config()
	cfg.EWSPath, cfg.Mailbox, cfg.Timezone, cfg.Interval = "/EWS/Exchange.asmx", "target@contoso.com", "UTC", 30
	cfg.StartTime, cfg.EndTime = time.Now().Format(time.RFC3339), time.Now().Add(time.Hour).Format(time.RFC3339)
	_ = freeBusy(t.Context(), cfg, logger.Discard(), nil)
	if got := f.bodies(); len(got) != 1 || strings.Contains(got[0], "ExchangeImpersonation") || !strings.Contains(got[0], cfg.Mailbox) {
		t.Errorf("requests %q", got)
	}
}
