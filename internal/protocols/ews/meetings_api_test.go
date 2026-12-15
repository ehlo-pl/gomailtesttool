package ews

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestFindCalendarItems(t *testing.T) {
	f := newFakeEWS(t)
	f.on("FindItem", func(string) string {
		return soapOK(`<m:FindItemResponse><m:ResponseMessages><m:FindItemResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode><m:RootFolder TotalItemsInView="2" IncludesLastItemInRange="true"><t:Items>
<t:CalendarItem><t:ItemId Id="cal1" ChangeKey="ck1"/><t:Subject>hybridtest meeting abc</t:Subject><t:Start>2026-12-15T10:00:00Z</t:Start><t:End>2026-12-15T10:30:00Z</t:End><t:IsMeeting>true</t:IsMeeting><t:MyResponseType>Tentative</t:MyResponseType></t:CalendarItem>
<t:CalendarItem><t:ItemId Id="cal2" ChangeKey="ck2"/><t:Subject>other</t:Subject><t:Start>2026-12-15T11:00:00Z</t:Start><t:End>2026-12-15T12:00:00Z</t:End><t:IsMeeting>false</t:IsMeeting><t:MyResponseType>Organizer</t:MyResponseType></t:CalendarItem>
</t:Items></m:RootFolder></m:FindItemResponseMessage></m:ResponseMessages></m:FindItemResponse>`)
	})
	start := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	items, err := FindCalendarItems(context.Background(), f.config(), start, start.Add(4*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != "cal1" || items[0].ChangeKey != "ck1" || !items[0].IsMeeting || items[0].MyResponse != "Tentative" ||
		!items[0].Start.Equal(start.Add(time.Hour)) || items[1].IsMeeting {
		t.Fatalf("items = %+v", items)
	}
	req := f.bodies()[0]
	for _, want := range []string{`<m:CalendarView MaxEntriesReturned="200" StartDate="2026-12-15T09:00:00Z" EndDate="2026-12-15T13:00:00Z"/>`, `Id="calendar"`, `calendar:MyResponseType`} {
		if !strings.Contains(req, want) {
			t.Errorf("request lacks %s:\n%s", want, req)
		}
	}
	if _, err := FindCalendarItems(context.Background(), f.config(), start, start); err == nil {
		t.Error("empty window must be rejected")
	}
}

func TestRespondToMeeting(t *testing.T) {
	f := newFakeEWS(t)
	f.on("CreateItem", func(string) string {
		return soapOK(`<m:CreateItemResponse><m:ResponseMessages><m:CreateItemResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode><m:Items/></m:CreateItemResponseMessage></m:ResponseMessages></m:CreateItemResponse>`)
	})
	if err := RespondToMeeting(context.Background(), f.config(), ItemRef{ID: "cal1", ChangeKey: "ck1"}, "accept"); err != nil {
		t.Fatal(err)
	}
	req := f.bodies()[0]
	if !strings.Contains(req, `MessageDisposition="SendAndSaveCopy"`) || !strings.Contains(req, "<t:AcceptItem>") || !strings.Contains(req, `<t:ReferenceItemId Id="cal1" ChangeKey="ck1"/>`) {
		t.Errorf("request:\n%s", req)
	}
	if err := RespondToMeeting(context.Background(), f.config(), ItemRef{ID: "x"}, "maybe"); err == nil {
		t.Error("invalid response must be rejected")
	}
}

func TestMeetingAttendees(t *testing.T) {
	f := newFakeEWS(t)
	f.on("GetItem", func(string) string {
		return soapOK(`<m:GetItemResponse><m:ResponseMessages><m:GetItemResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode><m:Items><t:CalendarItem><t:ItemId Id="cal1"/>
<t:RequiredAttendees><t:Attendee><t:Mailbox><t:Name>Cloud 1</t:Name><t:EmailAddress>cl1@contoso.com</t:EmailAddress><t:RoutingType>SMTP</t:RoutingType></t:Mailbox><t:ResponseType>Accept</t:ResponseType></t:Attendee></t:RequiredAttendees>
<t:OptionalAttendees><t:Attendee><t:Mailbox><t:EmailAddress>op2@contoso.com</t:EmailAddress><t:RoutingType>SMTP</t:RoutingType></t:Mailbox><t:ResponseType>NoResponseReceived</t:ResponseType></t:Attendee></t:OptionalAttendees>
</t:CalendarItem></m:Items></m:GetItemResponseMessage></m:ResponseMessages></m:GetItemResponse>`)
	})
	got, err := MeetingAttendees(context.Background(), f.config(), "cal1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Address != "cl1@contoso.com" || got[0].Response != "Accept" || got[1].Response != "NoResponseReceived" {
		t.Fatalf("attendees = %+v", got)
	}
}
