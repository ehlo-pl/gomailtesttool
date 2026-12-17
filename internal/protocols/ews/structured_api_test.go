package ews

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const availabilityTwoMailboxes = `<m:GetUserAvailabilityResponse><m:FreeBusyResponseArray>
<m:FreeBusyResponse><m:ResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode></m:ResponseMessage>
<m:FreeBusyView><t:FreeBusyViewType>Detailed</t:FreeBusyViewType><t:CalendarEventArray>
<t:CalendarEvent><t:StartTime>2026-12-14T20:00:00</t:StartTime><t:EndTime>2026-12-14T21:00:00</t:EndTime><t:BusyType>Busy</t:BusyType>
<t:CalendarEventDetails><t:ID>x</t:ID><t:Subject>HYB F1 abc</t:Subject><t:Location>Room 1</t:Location></t:CalendarEventDetails></t:CalendarEvent>
<t:CalendarEvent><t:StartTime>2026-12-14T08:00:00</t:StartTime><t:EndTime>2026-12-14T09:00:00</t:EndTime><t:BusyType>Tentative</t:BusyType></t:CalendarEvent>
</t:CalendarEventArray></m:FreeBusyView></m:FreeBusyResponse>
<m:FreeBusyResponse><m:ResponseMessage ResponseClass="Error"><m:MessageText>Proxy request failed.</m:MessageText><m:ResponseCode>ErrorProxyRequestProcessingFailed</m:ResponseCode></m:ResponseMessage><m:FreeBusyView/></m:FreeBusyResponse>
</m:FreeBusyResponseArray></m:GetUserAvailabilityResponse>`

func TestQueryAvailability(t *testing.T) {
	f := newFakeEWS(t)
	f.on("GetUserAvailabilityRequest", func(string) string { return soapOK(availabilityTwoMailboxes) })
	start := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	res, err := QueryAvailability(context.Background(), f.config(), AvailabilityRequest{
		Mailboxes: []string{"op1@contoso.com", "cl1@contoso.com"},
		Start:     start, End: start.Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 {
		t.Fatalf("results = %d", len(res))
	}
	a := res[0]
	if !a.OK || a.Mailbox != "op1@contoso.com" || len(a.Events) != 2 || a.DetailLevel != DetailLimitedDetails {
		t.Fatalf("first = %+v", a)
	}
	hits := a.FindOverlapping(start.Add(20*time.Hour), start.Add(21*time.Hour))
	if len(hits) != 1 || hits[0].Status != FreeBusyStatusBusy || hits[0].Subject != "HYB F1 abc" {
		t.Fatalf("overlap = %+v", hits)
	}
	b := res[1]
	if b.OK || b.ErrorCode != "ErrorProxyRequestProcessingFailed" || b.DetailLevel != DetailNone {
		t.Fatalf("second = %+v", b)
	}
	body := f.bodies()[0]
	if !strings.Contains(body, "<t:RequestedView>Detailed</t:RequestedView>") || !strings.Contains(body, "cl1@contoso.com") {
		t.Errorf("request body: %s", body)
	}
}

func TestAvailabilityDetailLevelAvailabilityOnly(t *testing.T) {
	resp := soapOK(`<m:GetUserAvailabilityResponse><m:FreeBusyResponseArray><m:FreeBusyResponse><m:ResponseMessage ResponseClass="Success"/>
<m:FreeBusyView><t:CalendarEventArray><t:CalendarEvent><t:StartTime>2026-12-14T20:00:00</t:StartTime><t:EndTime>2026-12-14T21:00:00</t:EndTime><t:BusyType>Busy</t:BusyType></t:CalendarEvent></t:CalendarEventArray></m:FreeBusyView>
</m:FreeBusyResponse></m:FreeBusyResponseArray></m:GetUserAvailabilityResponse>`)
	res, err := parseAvailability([]byte(resp), []string{"x@contoso.com"})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].DetailLevel != DetailAvailabilityOnly {
		t.Errorf("detail = %s", res[0].DetailLevel)
	}
}

func TestBuildAvailabilityBodyValidation(t *testing.T) {
	now := time.Now()
	bad := []AvailabilityRequest{
		{Start: now, End: now.Add(time.Hour)},
		{Mailboxes: []string{"a@b.c"}, Start: now, End: now},
		{Mailboxes: []string{"a@b.c"}, Start: now, End: now.Add(time.Hour), IntervalMinutes: 2},
		{Mailboxes: []string{"a@b.c"}, Start: now, End: now.Add(time.Hour), View: "everything"},
	}
	for i, r := range bad {
		if _, err := buildAvailabilityBody(r); err == nil {
			t.Errorf("case %d: expected error", i)
		}
	}
	body, err := buildAvailabilityBody(AvailabilityRequest{Mailboxes: []string{"a@b.c"}, Start: now, End: now.Add(time.Hour), View: "freebusy", IntervalMinutes: 15})
	if err != nil || !strings.Contains(body, "<t:RequestedView>FreeBusy</t:RequestedView>") || !strings.Contains(body, ">15<") {
		t.Fatalf("body = %s err = %v", body, err)
	}
}

func TestQueryAvailabilityFault(t *testing.T) {
	f := newFakeEWS(t)
	f.on("GetUserAvailabilityRequest", func(string) string {
		return soapOK(`<s:Fault><faultcode>s:Client</faultcode><faultstring>Microsoft.Exchange.InfoWorker.Common.Availability.ProxyWebRequestProcessingException</faultstring></s:Fault>`)
	})
	_, err := QueryAvailability(context.Background(), f.config(), AvailabilityRequest{
		Mailboxes: []string{"a@contoso.com"}, Start: time.Now(), End: time.Now().Add(time.Hour)})
	if err == nil || !strings.Contains(err.Error(), "ProxyWebRequest") {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateAndDeleteAppointment(t *testing.T) {
	f := newFakeEWS(t)
	f.on("CreateItem", func(string) string {
		return soapOK(`<m:CreateItemResponse><m:ResponseMessages><m:CreateItemResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode><m:Items><t:CalendarItem><t:ItemId Id="AAMkCal" ChangeKey="DwAA"/></t:CalendarItem></m:Items></m:CreateItemResponseMessage></m:ResponseMessages></m:CreateItemResponse>`)
	})
	f.on("DeleteItem", func(string) string {
		return soapOK(`<m:DeleteItemResponse><m:ResponseMessages><m:DeleteItemResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode></m:DeleteItemResponseMessage></m:ResponseMessages></m:DeleteItemResponse>`)
	})
	start := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
	ref, err := CreateAppointment(context.Background(), f.config(), Appointment{
		Subject: "HYB <F1>", Start: start, End: start.Add(time.Hour), ShowAs: "tentative", Location: "Lab"})
	if err != nil {
		t.Fatal(err)
	}
	if ref.ID != "AAMkCal" || ref.ChangeKey != "DwAA" {
		t.Fatalf("ref = %+v", ref)
	}
	body := f.bodies()[0]
	for _, want := range []string{`SendMeetingInvitations="SendToNone"`, "HYB &lt;F1&gt;", "<t:LegacyFreeBusyStatus>Tentative</t:LegacyFreeBusyStatus>", "<t:Start>2026-12-14T20:00:00Z</t:Start>", "<t:Location>Lab</t:Location>"} {
		if !strings.Contains(body, want) {
			t.Errorf("CreateItem body lacks %q", want)
		}
	}
	if strings.Contains(body, "RequiredAttendees") {
		t.Error("attendees without request")
	}
	if err := DeleteItem(context.Background(), f.config(), ref.ID, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.bodies()[1], `DeleteType="HardDelete"`) {
		t.Error("hard delete not requested")
	}
}

func TestBuildAppointmentBody(t *testing.T) {
	start := time.Now()
	if _, err := buildAppointmentBody(Appointment{Start: start, End: start.Add(time.Hour)}); err == nil {
		t.Error("missing subject accepted")
	}
	if _, err := buildAppointmentBody(Appointment{Subject: "x", Start: start, End: start}); err == nil {
		t.Error("empty window accepted")
	}
	if _, err := buildAppointmentBody(Appointment{Subject: "x", Start: start, End: start.Add(time.Hour), ShowAs: "away"}); err == nil {
		t.Error("bad show-as accepted")
	}
	body, err := buildAppointmentBody(Appointment{Subject: "x", Start: start, End: start.Add(time.Hour), Attendees: []string{"cl1@contoso.com"}})
	if err != nil || !strings.Contains(body, "SendToAllAndSaveCopy") || !strings.Contains(body, "cl1@contoso.com") {
		t.Fatalf("meeting body = %s err = %v", body, err)
	}
}

const autodiscoverOK = `<?xml version="1.0" encoding="utf-8"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>
<GetUserSettingsResponseMessage xmlns="http://schemas.microsoft.com/exchange/2010/Autodiscover"><Response xmlns:i="http://www.w3.org/2001/XMLSchema-instance">
<ErrorCode>NoError</ErrorCode><ErrorMessage/><UserResponses><UserResponse><ErrorCode>NoError</ErrorCode><ErrorMessage>No error.</ErrorMessage><RedirectTarget i:nil="true"/><UserSettingErrors/>
<UserSettings><UserSetting i:type="StringSetting"><Name>UserDisplayName</Name><Value>Hybrid Op1</Value></UserSetting>
<UserSetting i:type="StringSetting"><Name>InternalEwsUrl</Name><Value>https://ex01.contoso.local/EWS/Exchange.asmx</Value></UserSetting>
<UserSetting i:type="StringSetting"><Name>ExternalEwsUrl</Name><Value>https://mail.contoso.com/EWS/Exchange.asmx</Value></UserSetting></UserSettings>
</UserResponse></UserResponses></Response></GetUserSettingsResponseMessage></s:Body></s:Envelope>`

const autodiscoverRedirect = `<?xml version="1.0" encoding="utf-8"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>
<GetUserSettingsResponseMessage xmlns="http://schemas.microsoft.com/exchange/2010/Autodiscover"><Response>
<ErrorCode>NoError</ErrorCode><UserResponses><UserResponse><ErrorCode>RedirectAddress</ErrorCode><ErrorMessage>Redirection address.</ErrorMessage>
<RedirectTarget>cl1@contoso.mail.onmicrosoft.com</RedirectTarget><UserSettings/></UserResponse></UserResponses></Response></GetUserSettingsResponseMessage></s:Body></s:Envelope>`

func TestAutodiscoverParse(t *testing.T) {
	var ok AutodiscoverResult
	if err := parseAutodiscover([]byte(autodiscoverOK), &ok); err != nil {
		t.Fatal(err)
	}
	if !ok.OK() || ok.Redirected() || ok.EWSURL() != "https://mail.contoso.com/EWS/Exchange.asmx" || ok.Settings["UserDisplayName"] != "Hybrid Op1" {
		t.Fatalf("ok = %+v", ok)
	}
	var red AutodiscoverResult
	if err := parseAutodiscover([]byte(autodiscoverRedirect), &red); err != nil {
		t.Fatal(err)
	}
	if red.OK() || !red.Redirected() || red.RedirectTarget != "cl1@contoso.mail.onmicrosoft.com" {
		t.Fatalf("redirect = %+v", red)
	}
}

func TestAutodiscoverCall(t *testing.T) {
	f := newFakeEWS(t)
	f.on("Mailbox", func(string) string { return autodiscoverOK }) // matches <a:Mailbox>
	res, err := Autodiscover(context.Background(), f.config(), "op1@contoso.com")
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK() || res.EWSURL() == "" {
		t.Fatalf("res = %+v", res)
	}
}

func TestAutodiscoverV2ConfigForcesCloudVerification(t *testing.T) {
	cfg := autodiscoverV2Config(&Config{Host: "mail.contoso.com", SkipVerify: true, Port: 80}, DefaultCloudAutodiscoverHost)
	if cfg.SkipVerify {
		t.Fatal("SkipVerify inherited for outlook.office365.com")
	}
	if cfg.Host != DefaultCloudAutodiscoverHost {
		t.Fatalf("Host = %q", cfg.Host)
	}
	lab := autodiscoverV2Config(&Config{SkipVerify: true}, "127.0.0.1:443")
	if !lab.SkipVerify || lab.Host != "127.0.0.1" {
		t.Fatalf("lab config = host %q skip %v", lab.Host, lab.SkipVerify)
	}
}

func TestAutodiscoverV2(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/autodiscover/autodiscover.json/v1.0/cl1@contoso.mail.onmicrosoft.com") || r.URL.Query().Get("Protocol") != "EWS" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("v2 request must be anonymous")
		}
		_, _ = w.Write([]byte(`{"Protocol":"EWS","Url":"https://outlook.office365.com/EWS/Exchange.asmx"}`))
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "https://")
	cfg := &Config{SkipVerify: true, TLSVersion: "1.2", Timeout: 5 * time.Second}
	res, err := AutodiscoverV2(context.Background(), cfg, host, "cl1@contoso.mail.onmicrosoft.com")
	if err != nil {
		t.Fatal(err)
	}
	if res.URL != "https://outlook.office365.com/EWS/Exchange.asmx" {
		t.Fatalf("url = %s", res.URL)
	}
	if _, err := AutodiscoverV2(context.Background(), cfg, host, "nobody@contoso.com"); err == nil {
		t.Error("404 must be an error")
	}
}
