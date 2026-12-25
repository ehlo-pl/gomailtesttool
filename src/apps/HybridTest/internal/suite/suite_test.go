package suite

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/config"
	"github.com/ehlo-pl/gomailtesttool/internal/common/fetch"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/ews"
)

// ---- fake clock ----

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Sleep(_ context.Context, d time.Duration) error {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
	return nil
}

// ---- fake backend ----

type stored struct {
	key    string
	folder string
	raw    []byte
	// visibleAt is when the message shows up in the mailbox.
	visibleAt time.Time
}

type fakeBackend struct {
	mu    sync.Mutex
	clock *clock
	plan  *config.Plan
	boxes map[string][]*stored // address -> messages
	n     int
	// deliver decides what happens to a sent message: delay, folder and
	// extra headers; drop=true loses it.
	deliver func(from, to string) (delay time.Duration, folder, headers string, drop bool)
	// logonErr fails Logon/Fetcher for an endpoint name.
	logonErr map[string]error
	sendErr  map[string]error
	deleted  []string

	// calendars
	seeds     map[string]map[string]Seed // address -> id -> seed
	removed   []string
	fbError   map[string]string // "viewer>owner" -> error code
	fbDetail  map[string]bool   // "viewer>owner" -> subject visible
	fbFails   map[string]int    // "viewer>owner" -> number of failing attempts before success
	fbQueries map[string]int
	seedErr   map[string]error // owner address -> error

	autod map[string]*ews.AutodiscoverResult // email -> answer
	v2    map[string]*ews.AutodiscoverV2Result

	// meetings, keyed "organizer>attendee" where it says so
	meetings     map[string]*fakeMeeting
	meetingDelay time.Duration
	inviteDrop   map[string]bool
	responseDrop map[string]bool
	timeShift    map[string]time.Duration
	respondErr   map[string]error // attendee address -> error
}

type fakeMeeting struct {
	org, att, subject      string
	start, end             time.Time
	created, acceptedAt    time.Time
	accepted               bool
	orgDeleted, attDeleted bool
}

func newFake(p *config.Plan, c *clock) *fakeBackend {
	return &fakeBackend{
		clock: c, plan: p, boxes: map[string][]*stored{},
		deliver: func(string, string) (time.Duration, string, string, bool) {
			return time.Minute, "inbox", "X-MS-Exchange-Organization-AuthAs: Internal\r\n", false
		},
		logonErr: map[string]error{}, sendErr: map[string]error{},
		seeds: map[string]map[string]Seed{}, fbError: map[string]string{}, fbDetail: map[string]bool{},
		fbFails: map[string]int{}, fbQueries: map[string]int{}, seedErr: map[string]error{},
		autod: map[string]*ews.AutodiscoverResult{}, v2: map[string]*ews.AutodiscoverV2Result{},
		meetings: map[string]*fakeMeeting{}, meetingDelay: 2 * time.Minute, inviteDrop: map[string]bool{},
		responseDrop: map[string]bool{}, timeShift: map[string]time.Duration{}, respondErr: map[string]error{},
	}
}

func (f *fakeBackend) Logon(_ context.Context, mb *config.Mailbox) error { return f.logonErr[mb.Name] }

func (f *fakeBackend) Autodiscover(_ context.Context, _ *config.Mailbox, email string) (*ews.AutodiscoverResult, error) {
	if a, ok := f.autod[email]; ok {
		return a, nil
	}
	return nil, errors.New("HTTP 401 Unauthorized")
}

func (f *fakeBackend) CloudAutodiscover(_ context.Context, _ *config.Mailbox, _ string, email string) (*ews.AutodiscoverV2Result, error) {
	if a, ok := f.v2[email]; ok {
		return a, nil
	}
	return nil, errors.New("HTTP 404 Not Found")
}

type fakeSender struct {
	f    *fakeBackend
	from string
	err  error
}

func (s *fakeSender) Send(_ context.Context, m send.Message) (send.Result, error) {
	if s.err != nil {
		return send.Result{}, s.err
	}
	f := s.f
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, to := range m.To {
		delay, folder, headers, drop := f.deliver(s.from, to)
		if drop {
			continue
		}
		f.n++
		received := fmt.Sprintf("Received: from x by y; %s\r\n", f.clock.Now().Add(delay).Format(time.RFC1123Z))
		f.boxes[to] = append(f.boxes[to], &stored{
			key: fmt.Sprintf("k%d", f.n), folder: folder,
			raw:       append([]byte(received+headers), m.Raw...),
			visibleAt: f.clock.Now().Add(delay),
		})
	}
	return send.Result{ServerResponse: "250 OK"}, nil
}
func (s *fakeSender) Close() error { return nil }

func (f *fakeBackend) Sender(_ context.Context, ep *config.Endpoint) (send.Sender, error) {
	return &fakeSender{f: f, from: config.AddressOf(ep), err: f.sendErr[ep.Name]}, nil
}

type fakeSession struct {
	f    *fakeBackend
	addr string
}

func (s *fakeSession) Fetch(ctx context.Context, c fetch.Criteria, sink fetch.Sink) error {
	s.f.mu.Lock()
	var list []*stored
	for _, m := range s.f.boxes[s.addr] {
		folder := c.Folder
		if folder == "" {
			folder = "inbox"
		}
		if m.folder == folder && !m.visibleAt.After(s.f.clock.Now()) {
			list = append(list, m)
		}
	}
	s.f.mu.Unlock()
	for _, m := range list {
		if c.SkipKey != nil && c.SkipKey(m.key) {
			continue
		}
		if err := sink(ctx, fetch.RawMessage{Key: m.key, Raw: m.raw}); err != nil {
			return err
		}
	}
	return nil
}
func (s *fakeSession) Delete(_ context.Context, key string) error {
	s.f.mu.Lock()
	s.f.deleted = append(s.f.deleted, key)
	s.f.mu.Unlock()
	return nil
}
func (s *fakeSession) Close() error { return nil }

func (f *fakeBackend) Fetcher(_ context.Context, ep *config.Endpoint) (fetch.Session, error) {
	if err := f.logonErr[ep.Name]; err != nil {
		return nil, err
	}
	return &fakeSession{f: f, addr: config.AddressOf(ep)}, nil
}

type fakeCal struct {
	f    *fakeBackend
	addr string
}

func (c *fakeCal) CreateSeed(_ context.Context, s Seed) (string, error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	if len(s.Attendees) > 0 {
		c.f.n++
		id := fmt.Sprintf("mtg-%d", c.f.n)
		c.f.meetings[id] = &fakeMeeting{org: c.addr, att: s.Attendees[0], subject: s.Subject, start: s.Start, end: s.End, created: c.f.clock.Now()}
		return id, nil
	}
	if err := c.f.seedErr[c.addr]; err != nil {
		return "", err
	}
	if c.f.seeds[c.addr] == nil {
		c.f.seeds[c.addr] = map[string]Seed{}
	}
	id := "seed-" + c.addr
	c.f.seeds[c.addr][id] = s
	return id, nil
}

func (c *fakeCal) DeleteSeed(_ context.Context, id string) error {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	if m := c.f.meetings[id]; m != nil {
		m.orgDeleted = true
		return nil
	}
	if m := c.f.meetings[strings.TrimPrefix(id, "att-")]; m != nil {
		m.attDeleted = true
		return nil
	}
	delete(c.f.seeds[c.addr], id)
	c.f.removed = append(c.f.removed, id)
	return nil
}

func (c *fakeCal) Availability(_ context.Context, targets []string, start, end time.Time) ([]Availability, error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	var out []Availability
	for _, t := range targets {
		key := c.addr + ">" + t
		c.f.fbQueries[key]++
		if c.f.fbQueries[key] <= c.f.fbFails[key] {
			out = append(out, Availability{Mailbox: t, ErrorCode: "ErrorProxyRequestProcessingFailed"})
			continue
		}
		if code := c.f.fbError[key]; code != "" {
			out = append(out, Availability{Mailbox: t, ErrorCode: code, ErrorMessage: "failed"})
			continue
		}
		av := Availability{Mailbox: t, OK: true, DetailLevel: config.DetailAvailabilityOnly}
		for _, s := range c.f.seeds[t] {
			if s.Start.Before(end) && s.End.After(start) {
				ev := Event{Start: s.Start, End: s.End, Status: "busy"}
				if c.f.fbDetail[key] {
					ev.Subject = s.Subject
					av.DetailLevel = config.DetailLimitedDetails
				}
				av.Events = append(av.Events, ev)
			}
		}
		out = append(out, av)
	}
	return out, nil
}

func (c *fakeCal) FindItems(_ context.Context, start, end time.Time) ([]CalendarItem, error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	var out []CalendarItem
	for id, m := range c.f.meetings {
		key := m.org + ">" + m.att
		if m.att != c.addr || m.attDeleted || c.f.inviteDrop[key] || c.f.clock.Now().Before(m.created.Add(c.f.meetingDelay)) {
			continue
		}
		shift := c.f.timeShift[key]
		if !m.start.Add(shift).Before(end) || !m.end.Add(shift).After(start) {
			continue
		}
		resp := RespTentative
		if m.accepted {
			resp = RespAccepted
		}
		out = append(out, CalendarItem{ID: "att-" + id, Subject: m.subject, Start: m.start.Add(shift), End: m.end.Add(shift), Response: resp})
	}
	return out, nil
}

func (c *fakeCal) Respond(_ context.Context, item CalendarItem, response string) error {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	if err := c.f.respondErr[c.addr]; err != nil {
		return err
	}
	m := c.f.meetings[strings.TrimPrefix(item.ID, "att-")]
	if m == nil || response != "accept" {
		return fmt.Errorf("bad respond %s %s", item.ID, response)
	}
	m.accepted, m.acceptedAt = true, c.f.clock.Now()
	return nil
}

func (c *fakeCal) Attendees(_ context.Context, id string) ([]AttendeeStatus, error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	m := c.f.meetings[id]
	if m == nil || m.org != c.addr {
		return nil, fmt.Errorf("no meeting %s in %s", id, c.addr)
	}
	resp := RespNone
	if m.accepted && !c.f.responseDrop[m.org+">"+m.att] && !c.f.clock.Now().Before(m.acceptedAt.Add(c.f.meetingDelay)) {
		resp = RespAccepted
	}
	return []AttendeeStatus{{Address: strings.ToUpper(m.att), Response: resp}}, nil
}

func (f *fakeBackend) Calendar(_ context.Context, mb *config.Mailbox) (Calendar, error) {
	if err := f.logonErr[mb.Name]; err != nil {
		return nil, err
	}
	return &fakeCal{f: f, addr: mb.Address}, nil
}

// ---- helpers ----

func testPlan(t *testing.T) *config.Plan {
	t.Helper()
	y := map[string]any{
		"endpoints": map[string]any{
			"op1": map[string]any{"protocol": "ews", "host": "mail.contoso.com", "username": "op1@contoso.com", "password": "x"},
			"op2": map[string]any{"protocol": "ews", "host": "mail.contoso.com", "username": "op2@contoso.com", "password": "x"},
			"cl1": map[string]any{"protocol": "msgraph", "mailbox": "cl1@contoso.com", "secret": "s"},
			"cl2": map[string]any{"protocol": "msgraph", "mailbox": "cl2@contoso.com", "secret": "s"},
			"ext": map[string]any{"protocol": "imap", "host": "imap.example.net", "username": "probe", "password": "x", "address": "probe@example.net"},
		},
		"mailboxes": map[string]any{"onprem": []any{"op1", "op2"}, "cloud": []any{"cl1", "cl2"}, "external": []any{"ext"}},
		"expect":    map[string]any{"freebusy_detail": "LimitedDetails"},
		"mailflow":  map[string]any{"timeout": "10m", "warn_after": "3m", "poll": "30s"},
	}
	p, err := config.PlanFromMap(y, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func runner(p *config.Plan, f *fakeBackend, c *clock, sel ...string) *Runner {
	return &Runner{Plan: p, Backend: f, Now: c.Now, Sleep: c.Sleep, Select: MatchSelector(sel)}
}

func byID(results []Result) map[string]Result {
	m := map[string]Result{}
	for _, r := range results {
		m[r.ID] = r
	}
	return m
}

// ---- tests ----

func TestListIDs(t *testing.T) {
	p := testPlan(t)
	var ids []string
	for _, s := range List(p, nil) {
		ids = append(ids, s.ID)
	}
	want := []string{
		"discovery.onprem.op1", "discovery.onprem.op2", "discovery.cloud.cl1", "discovery.cloud.cl2",
		"access.op1", "access.op2", "access.cl1", "access.cl2", "access.ext",
		"mailflow.op1-to-cl1", "mailflow.op2-to-cl1", "mailflow.cl1-to-op1", "mailflow.cl2-to-op1",
		"mailflow.op1-to-op2", "mailflow.cl1-to-cl2", "mailflow.op1-to-ext", "mailflow.cl1-to-ext",
		"freebusy.cl1-sees-op1", "freebusy.op1-sees-cl1", "freebusy.op2-sees-op1", "freebusy.cl2-sees-cl1",
		"meetings.op1-invites-cl1", "meetings.cl1-invites-op1", "meetings.op1-invites-op2", "meetings.cl1-invites-cl2",
	}
	if strings.Join(ids, " ") != strings.Join(want, " ") {
		t.Errorf("ids:\n got %v\nwant %v", ids, want)
	}
	sel := List(p, MatchSelector([]string{"freebusy", "mailflow.op1-*"}))
	if len(sel) != 4+3 { // 4 free/busy + op1-to-cl1, op1-to-op2, op1-to-ext
		t.Errorf("selected %d: %v", len(sel), sel)
	}
}

func TestMailflowAllDelivered(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	p := testPlan(t)
	f := newFake(p, c)
	res := runner(p, f, c, "mailflow").Run(context.Background())
	if len(res) != 8 {
		t.Fatalf("results = %d", len(res))
	}
	for _, r := range res {
		if r.Status != Pass {
			t.Errorf("%s: %s %s", r.ID, r.Status, r.Message)
		}
	}
	m := byID(res)
	if m["mailflow.op1-to-cl1"].Evidence["latency_seconds"] != float64(60) {
		t.Errorf("latency = %v", m["mailflow.op1-to-cl1"].Evidence["latency_seconds"])
	}
	if len(f.deleted) != 8 {
		t.Errorf("deleted %d probes, want 8", len(f.deleted))
	}
}

func TestMailflowProblems(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	p := testPlan(t)
	f := newFake(p, c)
	f.deliver = func(from, to string) (time.Duration, string, string, bool) {
		switch {
		case from == "op1@contoso.com" && to == "cl1@contoso.com":
			return time.Minute, "inbox", "X-MS-Exchange-Organization-AuthAs: Anonymous\r\n", false
		case from == "op2@contoso.com":
			return time.Minute, "junkemail", "X-MS-Exchange-Organization-AuthAs: Internal\r\n", false
		case from == "cl1@contoso.com" && to == "op1@contoso.com":
			return 5 * time.Minute, "inbox", "X-MS-Exchange-Organization-AuthAs: Internal\r\n", false
		case from == "cl2@contoso.com":
			return 0, "", "", true
		case to == "probe@example.net":
			return time.Minute, "inbox", "", false // no Exchange headers: fine outside the org
		}
		return time.Minute, "inbox", "X-MS-Exchange-Organization-AuthAs: Internal\r\n", false
	}
	f.sendErr["cl2"] = nil
	res := byID(runner(p, f, c, "mailflow").Run(context.Background()))
	check := func(id string, st Status, msg string) {
		t.Helper()
		r := res[id]
		if r.Status != st || !strings.Contains(r.Message, msg) {
			t.Errorf("%s = %s %q, want %s containing %q", id, r.Status, r.Message, st, msg)
		}
	}
	check("mailflow.op1-to-cl1", Fail, "AuthAs is Anonymous")
	check("mailflow.op2-to-cl1", Fail, "Junk")
	check("mailflow.cl1-to-op1", Warn, "slower than 3m")
	check("mailflow.cl2-to-op1", Fail, "not delivered within 10m")
	check("mailflow.op1-to-ext", Pass, "delivered")
	check("mailflow.op1-to-op2", Pass, "AuthAs Internal")
}

func TestMailflowSendAndCheckErrors(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	p := testPlan(t)
	f := newFake(p, c)
	f.sendErr["op2"] = errors.New("ErrorAccessDenied")
	f.logonErr["ext"] = errors.New("LOGIN failed")
	res := byID(runner(p, f, c, "mailflow").Run(context.Background()))
	if r := res["mailflow.op2-to-cl1"]; r.Status != Fail || !strings.Contains(r.Message, "could not be sent") {
		t.Errorf("send error: %s %s", r.Status, r.Message)
	}
	if r := res["mailflow.op1-to-ext"]; r.Status != Fail || !strings.Contains(r.Message, "could not be checked: open ext: LOGIN failed") {
		t.Errorf("check error: %s %s", r.Status, r.Message)
	}
}

func TestMailflowExpectedHeaders(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	p := testPlan(t)
	p.Expect.Headers = map[string]string{"x-ms-exchange-organization-authsource": "contoso.local", "x-required": ""}
	f := newFake(p, c)
	f.deliver = func(string, string) (time.Duration, string, string, bool) {
		return time.Minute, "inbox", "X-MS-Exchange-Organization-AuthAs: Internal\r\nX-MS-Exchange-Organization-AuthSource: EX01.contoso.local\r\n", false
	}
	r := byID(runner(p, f, c, "mailflow.op1-to-cl1").Run(context.Background()))["mailflow.op1-to-cl1"]
	if r.Status != Fail || !strings.Contains(r.Message, "header x-required missing") || strings.Contains(r.Message, "AuthSource") {
		t.Errorf("headers: %s %s", r.Status, r.Message)
	}
}

func TestFreeBusy(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 14, 9, 17, 0, 0, time.UTC)}
	p := testPlan(t)
	f := newFake(p, c)
	f.fbDetail["cl1@contoso.com>op1@contoso.com"] = true                   // LimitedDetails as expected
	f.fbFails["op1@contoso.com>cl1@contoso.com"] = 1                       // first attempt fails, then AvailabilityOnly
	f.fbError["op2@contoso.com>op1@contoso.com"] = "ErrorNoFreeBusyAccess" // baseline broken
	res := byID(runner(p, f, c, "freebusy").Run(context.Background()))
	if r := res["freebusy.cl1-sees-op1"]; r.Status != Pass || r.Evidence["detail_level"] != config.DetailLimitedDetails {
		t.Errorf("cl1-sees-op1: %s %s %v", r.Status, r.Message, r.Evidence)
	}
	if r := res["freebusy.op1-sees-cl1"]; r.Status != Warn || !strings.Contains(r.Message, "expected LimitedDetails") || len(r.Steps) < 3 {
		t.Errorf("op1-sees-cl1: %s %s %v", r.Status, r.Message, r.Steps)
	}
	if r := res["freebusy.op2-sees-op1"]; r.Status != Fail || !strings.Contains(r.Message, "ErrorNoFreeBusyAccess") {
		t.Errorf("op2-sees-op1: %s %s", r.Status, r.Message)
	}
	if r := res["freebusy.cl2-sees-cl1"]; r.Status != Pass {
		t.Errorf("baseline detail must not be judged: %s %s", r.Status, r.Message)
	}
	if len(f.removed) != 2 || len(f.seeds["op1@contoso.com"]) != 0 || len(f.seeds["cl1@contoso.com"]) != 0 {
		t.Errorf("seeds not cleaned up: removed %v", f.removed)
	}
	start := res["freebusy.cl1-sees-op1"].Evidence["slot_start"].(time.Time)
	if !start.Equal(time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("slot start = %s, want next hour + 26h", start)
	}
}

func TestFreeBusySeedFailure(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	p := testPlan(t)
	f := newFake(p, c)
	f.seedErr["cl1@contoso.com"] = errors.New("ErrorAccessDenied (Calendars.ReadWrite missing)")
	f.fbDetail["cl1@contoso.com>op1@contoso.com"] = true
	res := byID(runner(p, f, c, "freebusy").Run(context.Background()))
	if r := res["freebusy.op1-sees-cl1"]; r.Status != Fail || !strings.Contains(r.Message, "could not create the appointment") {
		t.Errorf("op1-sees-cl1: %s %s", r.Status, r.Message)
	}
	if r := res["freebusy.cl1-sees-op1"]; r.Status != Pass {
		t.Errorf("other direction must still run: %s %s", r.Status, r.Message)
	}
}

func TestDiscoveryAndAccess(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	p := testPlan(t)
	f := newFake(p, c)
	f.autod["op1@contoso.com"] = &ews.AutodiscoverResult{ErrorCode: "NoError", Settings: map[string]string{"ExternalEwsUrl": "https://mail.contoso.com/EWS/Exchange.asmx"}}
	f.autod["op2@contoso.com"] = &ews.AutodiscoverResult{ErrorCode: "RedirectAddress", RedirectTarget: "op2@contoso.mail.onmicrosoft.com"}
	f.autod["cl1@contoso.com"] = &ews.AutodiscoverResult{ErrorCode: "RedirectAddress", RedirectTarget: "cl1@contoso.mail.onmicrosoft.com"}
	f.v2["cl1@contoso.mail.onmicrosoft.com"] = &ews.AutodiscoverV2Result{URL: "https://outlook.office365.com/EWS/Exchange.asmx"}
	f.autod["cl2@contoso.com"] = &ews.AutodiscoverResult{ErrorCode: "InvalidUser", ErrorMessage: "Invalid user"}
	f.logonErr["cl2"] = errors.New("403 Forbidden")
	res := byID(runner(p, f, c, "discovery", "access").Run(context.Background()))
	want := map[string]Status{
		"discovery.onprem.op1": Pass, "discovery.onprem.op2": Fail,
		"discovery.cloud.cl1": Pass, "discovery.cloud.cl2": Fail,
		"access.op1": Pass, "access.cl2": Fail, "access.ext": Pass,
	}
	for id, st := range want {
		if res[id].Status != st {
			t.Errorf("%s = %s (%s), want %s", id, res[id].Status, res[id].Message, st)
		}
	}
	if !strings.Contains(res["discovery.cloud.cl2"].Message, "InvalidUser") {
		t.Errorf("cl2 message: %s", res["discovery.cloud.cl2"].Message)
	}
}

func TestOverallAndCounts(t *testing.T) {
	rs := []Result{{Status: Pass}, {Status: Warn}, {Status: Skip}}
	if Overall(rs) != Warn {
		t.Error("overall")
	}
	rs = append(rs, Result{Status: Fail})
	if Overall(rs) != Fail || Counts(rs)[Pass] != 1 {
		t.Error("fail")
	}
	if Overall(nil) != Pass {
		t.Error("empty")
	}
}

func TestMeetingsAll(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 14, 9, 10, 0, 0, time.UTC)}
	p := testPlan(t)
	f := newFake(p, c)
	res := runner(p, f, c, "meetings").Run(context.Background())
	if len(res) != 4 {
		t.Fatalf("results = %d", len(res))
	}
	for _, r := range res {
		if r.Status != Pass {
			t.Errorf("%s: %s %s", r.ID, r.Status, r.Message)
		}
		if r.Evidence["invitation_seconds"] == nil || r.Evidence["response_seconds"] == nil {
			t.Errorf("%s: evidence %v", r.ID, r.Evidence)
		}
	}
	slots := map[time.Time]bool{}
	for id, m := range f.meetings {
		if !m.orgDeleted || !m.attDeleted {
			t.Errorf("%s not cleaned up: %+v", id, m)
		}
		if !m.start.Equal(m.start.Truncate(time.Hour)) || m.start.Sub(c.t) < 50*time.Hour {
			t.Errorf("%s slot %s", id, m.start)
		}
		slots[m.start] = true
	}
	if len(slots) != 4 {
		t.Errorf("meetings share slots: %v", slots)
	}
}

func TestMeetingsProblems(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	p := testPlan(t)
	f := newFake(p, c)
	f.inviteDrop["cl1@contoso.com>op1@contoso.com"] = true
	f.responseDrop["op1@contoso.com>cl1@contoso.com"] = true
	f.timeShift["op1@contoso.com>op2@contoso.com"] = time.Hour
	f.respondErr["cl2@contoso.com"] = errors.New("ErrorAccessDenied")
	got := byID(runner(p, f, c, "meetings").Run(context.Background()))
	check := func(id string, st Status, sub string) {
		t.Helper()
		r := got[id]
		if r.Status != st || !strings.Contains(r.Message, sub) {
			t.Errorf("%s: %s %q, want %s containing %q", id, r.Status, r.Message, st, sub)
		}
	}
	check("meetings.cl1-invites-op1", Fail, "did not appear in the calendar")
	check("meetings.op1-invites-cl1", Fail, "acceptance did not reach op1@contoso.com")
	check("meetings.op1-invites-op2", Warn, "time zone")
	check("meetings.cl1-invites-cl2", Fail, "could not accept")
	for id, m := range f.meetings {
		if !m.orgDeleted {
			t.Errorf("%s: organizer copy not cancelled", id)
		}
	}
}
