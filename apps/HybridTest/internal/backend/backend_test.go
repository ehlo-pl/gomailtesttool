package backend

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/config"
	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/suite"
)

// fakeExchange is a minimal on-premises Exchange: EWS (GetFolder,
// CreateItem MIME / calendar, FindItem, GetItem, DeleteItem,
// GetUserAvailability), SOAP Autodiscover and the Exchange Online
// Autodiscover v2 JSON endpoint. Mailboxes are keyed by the Basic-auth user.
type fakeExchange struct {
	srv *httptest.Server

	mu       sync.Mutex
	next     int
	items    map[string]*fakeItem // id -> item
	deleted  []string
	autodReq []string
}

type fakeItem struct {
	owner, folder, subject string
	received               time.Time
	mime                   []byte
	start, end             time.Time // calendar items
	calendar               bool
	// meetings: the organizer's item lists the attendee and its response;
	// the attendee's copy points to the organizer's item.
	attendee, response string
	orgItem            string
}

func soap(inner string) string {
	return `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body xmlns:m="http://schemas.microsoft.com/exchange/services/2006/messages" xmlns:t="http://schemas.microsoft.com/exchange/services/2006/types">` + inner + `</s:Body></s:Envelope>`
}

func okMsg(op, extra string) string {
	return soap(fmt.Sprintf(`<m:%[1]sResponse><m:ResponseMessages><m:%[1]sResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode>%[2]s</m:%[1]sResponseMessage></m:ResponseMessages></m:%[1]sResponse>`, op, extra))
}

var (
	reMIME    = regexp.MustCompile(`<t:MimeContent[^>]*>([^<]+)</t:MimeContent>`)
	reItemID  = regexp.MustCompile(`<t:ItemId Id="([^"]+)"`)
	reFolder  = regexp.MustCompile(`<t:DistinguishedFolderId Id="([^"]+)"`)
	reTag     = func(tag string) *regexp.Regexp { return regexp.MustCompile(`<t:` + tag + `>([^<]*)</t:` + tag + `>`) }
	reSubject = reTag("Subject")
	reStart   = reTag("Start")
	reEnd     = reTag("End")
	reAddress = reTag("Address")
	reADMbx   = regexp.MustCompile(`<a:Mailbox>([^<]+)</a:Mailbox>`)
	reRefID   = regexp.MustCompile(`<t:ReferenceItemId Id="([^"]+)"`)
	reEmail   = reTag("EmailAddress")
)

func newFakeExchange(t *testing.T) *fakeExchange {
	t.Helper()
	f := &fakeExchange{items: map[string]*fakeItem{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeExchange) hostPort() (string, int) {
	h, p, _ := net.SplitHostPort(strings.TrimPrefix(f.srv.URL, "https://"))
	port, _ := strconv.Atoi(p)
	return h, port
}

func (f *fakeExchange) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/autodiscover/autodiscover.json/v1.0/") {
		addr := strings.TrimPrefix(r.URL.Path, "/autodiscover/autodiscover.json/v1.0/")
		if !strings.HasSuffix(addr, ".mail.onmicrosoft.com") {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"Protocol":"EWS","Url":"https://outlook.office365.com/EWS/Exchange.asmx"}`)
		return
	}
	user, _, ok := r.BasicAuth()
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="ews"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	b, _ := io.ReadAll(r.Body)
	body := string(b)
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case strings.Contains(body, "GetUserSettings"):
		f.autodReq = append(f.autodReq, user)
		_, _ = io.WriteString(w, f.autodiscover(firstMatch(reADMbx, body)))
	case strings.Contains(body, "<m:GetFolder"):
		_, _ = io.WriteString(w, okMsg("GetFolder", `<m:Folders><t:Folder><t:FolderId Id="inbox"/></t:Folder></m:Folders>`))
	case strings.Contains(body, "<m:CreateItem") && strings.Contains(body, "<t:MimeContent"):
		f.deliver(user, firstMatch(reMIME, body))
		_, _ = io.WriteString(w, okMsg("CreateItem", `<m:Items/>`))
	case strings.Contains(body, "<m:CreateItem") && strings.Contains(body, "<t:AcceptItem>"):
		att := f.items[firstMatch(reRefID, body)]
		if att == nil || att.owner != strings.ToLower(user) || !strings.Contains(body, `MessageDisposition="SendAndSaveCopy"`) {
			http.Error(w, "bad accept", http.StatusInternalServerError)
			return
		}
		att.response = "Accept"
		if org := f.items[att.orgItem]; org != nil {
			org.response = "Accept"
		}
		_, _ = io.WriteString(w, okMsg("CreateItem", `<m:Items/>`))
	case strings.Contains(body, "<m:CreateItem"):
		org := &fakeItem{owner: strings.ToLower(user), folder: "calendar", calendar: true, subject: firstMatch(reSubject, body),
			start: parseT(firstMatch(reStart, body)), end: parseT(firstMatch(reEnd, body))}
		id := f.add(org)
		if att := firstMatch(reEmail, body); att != "" {
			org.attendee, org.response = strings.ToLower(att), "NoResponseReceived"
			cp := *org
			cp.owner, cp.attendee, cp.response, cp.orgItem = org.attendee, "", "Tentative", id
			f.add(&cp)
		}
		_, _ = io.WriteString(w, okMsg("CreateItem", `<m:Items><t:CalendarItem><t:ItemId Id="`+id+`" ChangeKey="ck"/></t:CalendarItem></m:Items>`))
	case strings.Contains(body, "<m:FindItem") && strings.Contains(body, "<m:CalendarView"):
		_, _ = io.WriteString(w, f.calendarView(user))
	case strings.Contains(body, "<m:GetItem") && strings.Contains(body, "calendar:RequiredAttendees"):
		it := f.items[firstMatch(reItemID, body)]
		if it == nil {
			http.Error(w, "no item", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, okMsg("GetItem", `<m:Items><t:CalendarItem><t:RequiredAttendees><t:Attendee><t:Mailbox><t:EmailAddress>`+strings.ToUpper(it.attendee)+`</t:EmailAddress><t:RoutingType>SMTP</t:RoutingType></t:Mailbox><t:ResponseType>`+it.response+`</t:ResponseType></t:Attendee></t:RequiredAttendees></t:CalendarItem></m:Items>`))
	case strings.Contains(body, "<m:FindItem"):
		_, _ = io.WriteString(w, f.find(user, firstMatch(reFolder, body)))
	case strings.Contains(body, "<m:GetItem"):
		it := f.items[firstMatch(reItemID, body)]
		if it == nil {
			_, _ = io.WriteString(w, soap(`<m:GetItemResponse><m:ResponseMessages><m:GetItemResponseMessage ResponseClass="Error"><m:MessageText>not found</m:MessageText><m:ResponseCode>ErrorItemNotFound</m:ResponseCode></m:GetItemResponseMessage></m:ResponseMessages></m:GetItemResponse>`))
			return
		}
		_, _ = io.WriteString(w, okMsg("GetItem", `<m:Items><t:Message><t:MimeContent CharacterSet="UTF-8">`+base64.StdEncoding.EncodeToString(it.mime)+`</t:MimeContent></t:Message></m:Items>`))
	case strings.Contains(body, "<m:DeleteItem"):
		id := firstMatch(reItemID, body)
		delete(f.items, id)
		f.deleted = append(f.deleted, id)
		_, _ = io.WriteString(w, okMsg("DeleteItem", ""))
	case strings.Contains(body, "GetUserAvailabilityRequest"):
		_, _ = io.WriteString(w, f.availability(reAddress.FindAllStringSubmatch(body, -1)))
	default:
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}
}

func (f *fakeExchange) add(it *fakeItem) string {
	f.next++
	id := fmt.Sprintf("item%d", f.next)
	f.items[id] = it
	return id
}

// deliver stores the message in the inbox of each To recipient, with the
// header Exchange adds to authenticated internal mail.
func (f *fakeExchange) deliver(_ string, b64 string) {
	raw, _ := base64.StdEncoding.DecodeString(b64)
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		return
	}
	to, _ := msg.Header.AddressList("To")
	for _, a := range to {
		stored := append([]byte("Received: from ex01 by ex02; "+time.Now().UTC().Format(time.RFC1123Z)+"\r\nX-MS-Exchange-Organization-AuthAs: Internal\r\n"), raw...)
		f.add(&fakeItem{owner: strings.ToLower(a.Address), folder: "inbox", subject: msg.Header.Get("Subject"), received: time.Now().UTC(), mime: stored})
	}
}

func (f *fakeExchange) find(user, folder string) string {
	var items strings.Builder
	for id, it := range f.items {
		if it.calendar || it.owner != strings.ToLower(user) || it.folder != folder {
			continue
		}
		fmt.Fprintf(&items, `<t:Message><t:ItemId Id="%s" ChangeKey="ck"/><t:Subject>%s</t:Subject><t:DateTimeReceived>%s</t:DateTimeReceived></t:Message>`,
			id, xmlText(it.subject), it.received.Format("2006-01-02T15:04:05Z"))
	}
	return okMsg("FindItem", `<m:RootFolder IndexedPagingOffset="0" TotalItemsInView="0" IncludesLastItemInRange="true"><t:Items>`+items.String()+`</t:Items></m:RootFolder>`)
}

func (f *fakeExchange) calendarView(user string) string {
	var items strings.Builder
	for id, it := range f.items {
		if !it.calendar || it.owner != strings.ToLower(user) {
			continue
		}
		resp := it.response
		if it.attendee != "" {
			resp = "Organizer"
		}
		fmt.Fprintf(&items, `<t:CalendarItem><t:ItemId Id="%s" ChangeKey="ck"/><t:Subject>%s</t:Subject><t:Start>%s</t:Start><t:End>%s</t:End><t:IsMeeting>%t</t:IsMeeting><t:MyResponseType>%s</t:MyResponseType></t:CalendarItem>`,
			id, xmlText(it.subject), it.start.Format("2006-01-02T15:04:05Z"), it.end.Format("2006-01-02T15:04:05Z"), it.attendee != "" || it.orgItem != "", resp)
	}
	return okMsg("FindItem", `<m:RootFolder TotalItemsInView="0" IncludesLastItemInRange="true"><t:Items>`+items.String()+`</t:Items></m:RootFolder>`)
}

func (f *fakeExchange) availability(addrs [][]string) string {
	var out strings.Builder
	out.WriteString(`<m:GetUserAvailabilityResponse><m:FreeBusyResponseArray>`)
	for _, a := range addrs {
		out.WriteString(`<m:FreeBusyResponse><m:ResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode></m:ResponseMessage><m:FreeBusyView><t:FreeBusyViewType>Detailed</t:FreeBusyViewType><t:CalendarEventArray>`)
		for _, it := range f.items {
			if it.calendar && it.owner == strings.ToLower(a[1]) {
				fmt.Fprintf(&out, `<t:CalendarEvent><t:StartTime>%s</t:StartTime><t:EndTime>%s</t:EndTime><t:BusyType>Busy</t:BusyType><t:CalendarEventDetails><t:Subject>%s</t:Subject></t:CalendarEventDetails></t:CalendarEvent>`,
					it.start.Format("2006-01-02T15:04:05"), it.end.Format("2006-01-02T15:04:05"), xmlText(it.subject))
			}
		}
		out.WriteString(`</t:CalendarEventArray></m:FreeBusyView></m:FreeBusyResponse>`)
	}
	out.WriteString(`</m:FreeBusyResponseArray></m:GetUserAvailabilityResponse>`)
	return soap(out.String())
}

// autodiscover answers settings for on-premises mailboxes and a
// RedirectAddress for cloud (remote) mailboxes.
func (f *fakeExchange) autodiscover(email string) string {
	user := `<ErrorCode>NoError</ErrorCode><ErrorMessage>No error.</ErrorMessage><UserSettings><UserSetting><Name>ExternalEwsUrl</Name><Value>` + f.srv.URL + `/EWS/Exchange.asmx</Value></UserSetting></UserSettings>`
	if strings.HasPrefix(email, "cl") {
		local, _, _ := strings.Cut(email, "@")
		user = `<ErrorCode>RedirectAddress</ErrorCode><ErrorMessage>Redirection address.</ErrorMessage><RedirectTarget>` + local + `@contoso.mail.onmicrosoft.com</RedirectTarget><UserSettings/>`
	}
	return `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><GetUserSettingsResponseMessage xmlns="http://schemas.microsoft.com/exchange/2010/Autodiscover"><Response><ErrorCode>NoError</ErrorCode><UserResponses><UserResponse>` +
		user + `</UserResponse></UserResponses></Response></GetUserSettingsResponseMessage></s:Body></s:Envelope>`
}

func firstMatch(re *regexp.Regexp, s string) string {
	if m := re.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return ""
}

func parseT(s string) time.Time {
	t, _ := time.Parse("2006-01-02T15:04:05Z", s)
	return t
}

func xmlText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func testPlan(t *testing.T, f *fakeExchange) *config.Plan {
	t.Helper()
	host, port := f.hostPort()
	ews := func(user string) map[string]any {
		return map[string]any{"protocol": "ews", "host": host, "port": port, "username": user,
			"password": "${HYB_PW}", "authmethod": "Basic", "skipverify": true}
	}
	doc := map[string]any{
		"endpoints": map[string]any{
			"op1": ews("op1@contoso.com"),
			"op2": ews("op2@contoso.com"),
			"cl1": map[string]any{"protocol": "msgraph", "tenantid": "00000000-0000-0000-0000-000000000000",
				"clientid": "00000000-0000-0000-0000-000000000000", "secret": "${HYB_PW}", "mailbox": "cl1@contoso.com"},
		},
		"mailboxes": map[string]any{"onprem": []any{"op1", "op2"}, "cloud": []any{"cl1"}},
		"mailflow":  map[string]any{"timeout": "1m", "warn_after": "30s", "poll": "5s"},
		"freebusy":  map[string]any{"attempts": 2, "wait": "5s"},
	}
	plan, err := config.PlanFromMap(doc, func(k string) (string, bool) { return "pw", k == "HYB_PW" })
	if err != nil {
		t.Fatal(err)
	}
	if err := Check(plan); err != nil {
		t.Fatal(err)
	}
	// The config accepts only a host name; the fake listens on a port.
	plan.Discovery.CloudHost = net.JoinHostPort(host, strconv.Itoa(port))
	return plan
}

// TestBackendEndToEndEWS runs the on-premises tests through the real EWS
// client against the fake server: everything except Graph.
func TestBackendEndToEndEWS(t *testing.T) {
	f := newFakeExchange(t)
	plan := testPlan(t, f)
	want := map[string]bool{
		"discovery.onprem.op1":     true,
		"discovery.cloud.cl1":      true,
		"access.op1":               true,
		"access.op2":               true,
		"mailflow.op1-to-op2":      true,
		"freebusy.op2-sees-op1":    true,
		"meetings.op1-invites-op2": true,
	}
	r := &suite.Runner{
		Plan:    plan,
		Backend: New(nil),
		Select:  func(s suite.Spec) bool { return want[s.ID] },
		Sleep:   func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	results := r.Run(ctx)
	if len(results) != len(want) {
		t.Fatalf("got %d results, want %d", len(results), len(want))
	}
	for _, res := range results {
		if res.Status != suite.Pass {
			t.Errorf("%s: %s %s", res.Spec.ID, res.Status, res.Message)
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	for id, it := range f.items {
		t.Errorf("left behind: %s %+v", id, it.subject) // probe and seed must be deleted
	}
	if len(f.deleted) != 4 {
		t.Errorf("deleted = %v, want the probe, the seed and both meeting copies", f.deleted)
	}
	if len(f.autodReq) != 2 || f.autodReq[0] != "op1@contoso.com" || f.autodReq[1] != "op1@contoso.com" {
		t.Errorf("autodiscover requests as %v, want op1 twice", f.autodReq)
	}
}

func TestBackendLogonFailure(t *testing.T) {
	f := newFakeExchange(t)
	plan := testPlan(t, f)
	f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="ews"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
	err := New(nil).Logon(context.Background(), plan.OnPrem[0])
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v, want a 401", err)
	}
}

func TestViewEvents(t *testing.T) {
	start := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	evs := viewEvents("0221x3", start, 30*time.Minute)
	if len(evs) != 3 {
		t.Fatalf("events = %+v", evs)
	}
	if evs[0].Status != "busy" || !evs[0].Start.Equal(start.Add(30*time.Minute)) || !evs[0].End.Equal(start.Add(90*time.Minute)) {
		t.Errorf("busy block = %+v", evs[0])
	}
	if evs[1].Status != "tentative" || evs[2].Status != "oof" || !evs[2].Start.Equal(start.Add(150*time.Minute)) {
		t.Errorf("events = %+v", evs)
	}
}
