// Package backend connects the hybridtest suites to the gomailtest protocol
// packages: EWS for on-premises mailboxes, Microsoft Graph for Exchange
// Online, SMTP / IMAP / POP3 / Gmail for external mailboxes.
package backend

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/config"
	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/suite"
	"github.com/ehlo-pl/gomailtesttool/internal/common/fetch"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	"github.com/ehlo-pl/gomailtesttool/internal/common/validation"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/ews"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/gmail"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/imap"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/msgraph"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/pop3"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/smtp"
)

// Backend implements suite.Backend.
type Backend struct {
	Log *slog.Logger
}

// New returns a backend that logs to log.
func New(log *slog.Logger) *Backend {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Backend{Log: log}
}

var _ suite.Backend = (*Backend)(nil)

// ---- protocol configs from endpoint settings ----

func ewsConfig(ep *config.Endpoint) *ews.Config {
	cfg := ews.ConfigFromViper(ep.Viper())
	cfg.MailboxIsHint = true // 'mailbox' is the address of the account's own mailbox
	cfg.VerboseMode = false
	return cfg
}

func msgraphConfig(ep *config.Endpoint) *msgraph.Config {
	v := ep.Viper()
	v.SetDefault("maxretries", 3)
	cfg := msgraph.ConfigFromViper(v)
	cfg.VerboseMode = false
	return cfg
}

func smtpConfig(ep *config.Endpoint) *smtp.Config {
	v := ep.Viper()
	v.SetDefault("maxretries", 3)
	cfg := smtp.ConfigFromViper(v)
	cfg.VerboseMode = false
	return cfg
}

func imapConfig(ep *config.Endpoint) *imap.Config {
	v := ep.Viper()
	v.SetDefault("maxretries", 3)
	cfg := imap.ConfigFromViper(v)
	cfg.ConnectAddress = "" // 'address' is the mail address of the mailbox here, not a server
	if cfg.IMAPS && !v.IsSet("port") {
		cfg.Port = 993
	}
	cfg.VerboseMode = false
	return cfg
}

func pop3Config(ep *config.Endpoint) *pop3.Config {
	v := ep.Viper()
	v.SetDefault("maxretries", 3)
	cfg := pop3.ConfigFromViper(v)
	cfg.ConnectAddress = "" // 'address' is the mail address of the mailbox here, not a server
	if cfg.POP3S && !v.IsSet("port") {
		cfg.Port = 995
	}
	cfg.VerboseMode = false
	return cfg
}

func gmailConfig(ep *config.Endpoint) *gmail.Config {
	v := ep.Viper()
	v.SetDefault("maxretries", 3)
	cfg := gmail.ConfigFromViper(v)
	cfg.VerboseMode = false
	return cfg
}

// Check validates the settings of every endpoint before any network work.
func Check(p *config.Plan) error {
	var errs []error
	for _, name := range p.EndpointNames() {
		ep := p.Endpoints[name]
		if err := checkEndpoint(ep); err != nil {
			errs = append(errs, fmt.Errorf("endpoint %s (%s): %w", name, ep.Protocol, err))
		}
	}
	return errors.Join(errs...)
}

func checkEndpoint(ep *config.Endpoint) error {
	hostAuth := func(host, user, pass, token string, port int) error {
		if host == "" {
			return errors.New("'host' is required")
		}
		if err := validation.ValidateHostname(host); err != nil {
			return fmt.Errorf("invalid host: %w", err)
		}
		if err := validation.ValidatePort(port); err != nil {
			return fmt.Errorf("invalid port: %w", err)
		}
		if user == "" {
			return errors.New("'username' is required")
		}
		if pass == "" && token == "" {
			return errors.New("'password' or 'accesstoken' is required")
		}
		return nil
	}
	switch ep.Protocol {
	case "ews":
		return ews.PrepareConfig(ewsConfig(ep))
	case "msgraph":
		c := msgraphConfig(ep)
		if err := validation.ValidateEmail(c.Mailbox); err != nil {
			return fmt.Errorf("'mailbox': %w", err)
		}
		if c.BearerToken != "" {
			return nil
		}
		if err := validation.ValidateGUID(c.TenantID, "tenantid"); err != nil {
			return err
		}
		if err := validation.ValidateGUID(c.ClientID, "clientid"); err != nil {
			return err
		}
		if c.Delegated {
			return errors.New("delegated (interactive) authentication is not supported; use an app registration")
		}
		if c.Secret == "" && c.PfxPath == "" && c.Thumbprint == "" {
			return errors.New("one of 'secret', 'pfx' or 'thumbprint' is required (or 'bearertoken')")
		}
	case "smtp":
		c := smtpConfig(ep)
		if c.Host == "" && !c.UseMX {
			return errors.New("'host' is required (or 'use-mx: true')")
		}
		if c.Host != "" {
			if err := validation.ValidateHostname(c.Host); err != nil {
				return fmt.Errorf("invalid host: %w", err)
			}
		}
	case "imap":
		c := imapConfig(ep)
		return hostAuth(c.Host, c.Username, c.Password, c.AccessToken, c.Port)
	case "pop3":
		c := pop3Config(ep)
		return hostAuth(c.Host, c.Username, c.Password, c.AccessToken, c.Port)
	case "gmail":
		c := gmailConfig(ep)
		if c.OAuth {
			return errors.New("interactive OAuth is not supported; use a service account ('credentials') or 'bearertoken'")
		}
		if c.CredentialsFile == "" && c.BearerToken == "" {
			return errors.New("'credentials' (service account file) or 'bearertoken' is required")
		}
	}
	return nil
}

// ---- suite.Backend ----

// Logon opens the mailbox: GetFolder over EWS, a message listing over
// Graph (needs Mail.Read), a login for IMAP / POP3 / Gmail.
func (b *Backend) Logon(ctx context.Context, mb *config.Mailbox) error {
	if mb.Protocol() == "ews" {
		return ews.Verify(ctx, ewsConfig(mb.Endpoint))
	}
	s, err := b.Fetcher(ctx, mb.Endpoint)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	if mb.Protocol() == "msgraph" {
		return s.Fetch(ctx, fetch.Criteria{Since: time.Now(), Max: 1}, func(context.Context, fetch.RawMessage) error { return fetch.ErrStop })
	}
	return nil
}

// Autodiscover implements suite.Backend.
func (b *Backend) Autodiscover(ctx context.Context, as *config.Mailbox, email string) (*ews.AutodiscoverResult, error) {
	if as.Protocol() != "ews" {
		return nil, fmt.Errorf("autodiscover needs an ews endpoint, %s uses %s", as.Name, as.Protocol())
	}
	return ews.Autodiscover(ctx, ewsConfig(as.Endpoint), email)
}

// CloudAutodiscover implements suite.Backend.
func (b *Backend) CloudAutodiscover(ctx context.Context, as *config.Mailbox, host, email string) (*ews.AutodiscoverV2Result, error) {
	cfg := ewsConfig(as.Endpoint)
	if err := ews.PrepareConfig(cfg); err != nil {
		return nil, err
	}
	return ews.AutodiscoverV2(ctx, cfg, host, email)
}

// Sender implements suite.Backend.
func (b *Backend) Sender(ctx context.Context, ep *config.Endpoint) (send.Sender, error) {
	switch ep.Protocol {
	case "smtp":
		return smtp.OpenSender(smtpConfig(ep), b.Log)
	case "msgraph":
		return msgraph.OpenSender(ctx, msgraphConfig(ep), b.Log)
	case "ews":
		return ews.OpenSender(ctx, ewsConfig(ep), b.Log)
	}
	return nil, fmt.Errorf("endpoint %q: protocol %s cannot send", ep.Name, ep.Protocol)
}

// Fetcher implements suite.Backend.
func (b *Backend) Fetcher(ctx context.Context, ep *config.Endpoint) (fetch.Session, error) {
	switch ep.Protocol {
	case "msgraph":
		return msgraph.OpenFetchSession(ctx, msgraphConfig(ep), b.Log)
	case "ews":
		return ews.OpenFetchSession(ctx, ewsConfig(ep), b.Log)
	case "gmail":
		return gmail.OpenFetchSession(ctx, gmailConfig(ep), b.Log, true)
	case "imap":
		return imap.OpenFetchSession(ctx, imapConfig(ep), b.Log)
	case "pop3":
		return pop3.OpenFetchSession(ctx, pop3Config(ep), b.Log)
	}
	return nil, fmt.Errorf("endpoint %q: protocol %s cannot be checked", ep.Name, ep.Protocol)
}

// Calendar implements suite.Backend.
func (b *Backend) Calendar(ctx context.Context, mb *config.Mailbox) (suite.Calendar, error) {
	switch mb.Protocol() {
	case "ews":
		cfg := ewsConfig(mb.Endpoint)
		if err := ews.PrepareConfig(cfg); err != nil {
			return nil, err
		}
		return &ewsCalendar{cfg: cfg}, nil
	case "msgraph":
		c, err := msgraph.OpenCalendar(ctx, msgraphConfig(mb.Endpoint), b.Log)
		if err != nil {
			return nil, err
		}
		return &graphCalendar{cal: c}, nil
	}
	return nil, fmt.Errorf("mailbox %q: protocol %s has no calendar support", mb.Name, mb.Protocol())
}

// ---- calendars ----

// normStatus lower-cases a free/busy status (EWS "Busy", Graph "busy").
func normStatus(s string) string { return strings.ToLower(s) }

type ewsCalendar struct{ cfg *ews.Config }

func (c *ewsCalendar) CreateSeed(ctx context.Context, s suite.Seed) (string, error) {
	ref, err := ews.CreateAppointment(ctx, c.cfg, ews.Appointment{Subject: s.Subject, Body: s.Body, Start: s.Start, End: s.End, Attendees: s.Attendees})
	return ref.ID, err
}

func (c *ewsCalendar) DeleteSeed(ctx context.Context, id string) error {
	return ews.DeleteItem(ctx, c.cfg, id, true)
}

func (c *ewsCalendar) Availability(ctx context.Context, targets []string, start, end time.Time) ([]suite.Availability, error) {
	res, err := ews.QueryAvailability(ctx, c.cfg, ews.AvailabilityRequest{Mailboxes: targets, Start: start, End: end, View: "Detailed"})
	if err != nil {
		return nil, err
	}
	out := make([]suite.Availability, 0, len(res))
	for _, r := range res {
		a := suite.Availability{Mailbox: r.Mailbox, OK: r.OK, ErrorCode: r.ErrorCode, ErrorMessage: r.ErrorMessage, DetailLevel: r.DetailLevel}
		for _, e := range r.Events {
			a.Events = append(a.Events, suite.Event{Start: e.Start, End: e.End, Status: normStatus(e.Status), Subject: e.Subject})
		}
		out = append(out, a)
	}
	return out, nil
}

// ewsResponse normalizes an EWS ResponseType.
func ewsResponse(s string) string {
	switch strings.ToLower(s) {
	case "accept":
		return suite.RespAccepted
	case "tentative":
		return suite.RespTentative
	case "decline":
		return suite.RespDeclined
	case "organizer":
		return suite.RespOrganizer
	}
	return suite.RespNone // NoResponseReceived, Unknown
}

func (c *ewsCalendar) FindItems(ctx context.Context, start, end time.Time) ([]suite.CalendarItem, error) {
	items, err := ews.FindCalendarItems(ctx, c.cfg, start, end)
	if err != nil {
		return nil, err
	}
	out := make([]suite.CalendarItem, 0, len(items))
	for _, it := range items {
		out = append(out, suite.CalendarItem{ID: it.ID, ChangeKey: it.ChangeKey, Subject: it.Subject, Start: it.Start, End: it.End, Response: ewsResponse(it.MyResponse)})
	}
	return out, nil
}

func (c *ewsCalendar) Respond(ctx context.Context, item suite.CalendarItem, response string) error {
	return ews.RespondToMeeting(ctx, c.cfg, ews.ItemRef{ID: item.ID, ChangeKey: item.ChangeKey}, response)
}

func (c *ewsCalendar) Attendees(ctx context.Context, id string) ([]suite.AttendeeStatus, error) {
	ats, err := ews.MeetingAttendees(ctx, c.cfg, id)
	if err != nil {
		return nil, err
	}
	out := make([]suite.AttendeeStatus, 0, len(ats))
	for _, a := range ats {
		out = append(out, suite.AttendeeStatus{Address: a.Address, Response: ewsResponse(a.Response)})
	}
	return out, nil
}

type graphCalendar struct{ cal *msgraph.Calendar }

// graphResponse normalizes a Graph responseStatus.response.
func graphResponse(s string) string {
	switch strings.ToLower(s) {
	case "accepted":
		return suite.RespAccepted
	case "tentativelyaccepted":
		return suite.RespTentative
	case "declined":
		return suite.RespDeclined
	case "organizer":
		return suite.RespOrganizer
	}
	return suite.RespNone // none, notResponded
}

func (c *graphCalendar) FindItems(ctx context.Context, start, end time.Time) ([]suite.CalendarItem, error) {
	evs, err := c.cal.FindEvents(ctx, start, end)
	if err != nil {
		return nil, err
	}
	out := make([]suite.CalendarItem, 0, len(evs))
	for _, e := range evs {
		out = append(out, suite.CalendarItem{ID: e.ID, Subject: e.Subject, Start: e.Start, End: e.End, Response: graphResponse(e.Response)})
	}
	return out, nil
}

func (c *graphCalendar) Respond(ctx context.Context, item suite.CalendarItem, response string) error {
	return c.cal.RespondEvent(ctx, item.ID, response)
}

func (c *graphCalendar) Attendees(ctx context.Context, id string) ([]suite.AttendeeStatus, error) {
	ats, err := c.cal.Attendees(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]suite.AttendeeStatus, 0, len(ats))
	for _, a := range ats {
		out = append(out, suite.AttendeeStatus{Address: a.Address, Response: graphResponse(a.Response)})
	}
	return out, nil
}

func (c *graphCalendar) CreateSeed(ctx context.Context, s suite.Seed) (string, error) {
	return c.cal.CreateEvent(ctx, msgraph.EventSpec{Subject: s.Subject, Body: s.Body, Start: s.Start, End: s.End, Attendees: s.Attendees})
}

func (c *graphCalendar) DeleteSeed(ctx context.Context, id string) error {
	return c.cal.DeleteEvent(ctx, id)
}

func (c *graphCalendar) Availability(ctx context.Context, targets []string, start, end time.Time) ([]suite.Availability, error) {
	res, err := c.cal.QuerySchedule(ctx, targets, start, end, int(graphInterval/time.Minute))
	if err != nil {
		return nil, err
	}
	out := make([]suite.Availability, 0, len(res))
	for _, r := range res {
		a := suite.Availability{Mailbox: r.Schedule, OK: r.OK, ErrorCode: r.ErrorCode, ErrorMessage: r.ErrorMessage, DetailLevel: r.DetailLevel}
		for _, e := range r.Items {
			a.Events = append(a.Events, suite.Event{Start: e.Start, End: e.End, Status: normStatus(e.Status), Subject: e.Subject})
		}
		if len(a.Events) == 0 && r.OK {
			// Some answers (notably cross-premises) carry only the merged
			// availabilityView string.
			a.Events = viewEvents(r.AvailabilityView, start, graphInterval)
		}
		out = append(out, a)
	}
	return out, nil
}

const graphInterval = 30 * time.Minute

// viewStatus maps the digits of a Graph availabilityView.
var viewStatus = map[rune]string{'1': "tentative", '2': "busy", '3': "oof", '4': "workingelsewhere"}

// viewEvents turns an availabilityView ("0022000", one digit per interval
// from start) into events; free intervals are left out.
func viewEvents(view string, start time.Time, interval time.Duration) []suite.Event {
	var out []suite.Event
	for i, c := range view {
		st, ok := viewStatus[c]
		if !ok {
			continue
		}
		s := start.Add(time.Duration(i) * interval)
		if n := len(out); n > 0 && out[n-1].Status == st && out[n-1].End.Equal(s) {
			out[n-1].End = s.Add(interval)
			continue
		}
		out = append(out, suite.Event{Start: s, End: s.Add(interval), Status: st})
	}
	return out
}
