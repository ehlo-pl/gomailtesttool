package ews

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CalendarEntry is one item of a calendar view.
type CalendarEntry struct {
	ID        string    `json:"id"`
	ChangeKey string    `json:"change_key,omitempty"`
	Subject   string    `json:"subject"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	IsMeeting bool      `json:"is_meeting"`
	// MyResponse is the mailbox's own response type: Unknown, Organizer,
	// Tentative, Accept, Decline, NoResponseReceived.
	MyResponse string `json:"my_response"`
}

// AttendeeResponse is the response of one attendee as the organizer's copy
// of a meeting records it.
type AttendeeResponse struct {
	Address     string `json:"address"`
	RoutingType string `json:"routing_type,omitempty"`
	Response    string `json:"response"` // as CalendarEntry.MyResponse
}

// calendarViewMax bounds one FindCalendarItems answer.
const calendarViewMax = 200

const findCalendarSOAPBodyFmt = `    <m:FindItem Traversal="Shallow">
      <m:ItemShape>
        <t:BaseShape>IdOnly</t:BaseShape>
        <t:AdditionalProperties>
          <t:FieldURI FieldURI="item:Subject"/>
          <t:FieldURI FieldURI="calendar:Start"/>
          <t:FieldURI FieldURI="calendar:End"/>
          <t:FieldURI FieldURI="calendar:IsMeeting"/>
          <t:FieldURI FieldURI="calendar:MyResponseType"/>
        </t:AdditionalProperties>
      </m:ItemShape>
      <m:CalendarView MaxEntriesReturned="%d" StartDate="%s" EndDate="%s"/>
      <m:ParentFolderIds>
        <t:DistinguishedFolderId Id="calendar"/>
      </m:ParentFolderIds>
    </m:FindItem>`

const getAttendeesSOAPBodyFmt = `    <m:GetItem>
      <m:ItemShape>
        <t:BaseShape>IdOnly</t:BaseShape>
        <t:AdditionalProperties>
          <t:FieldURI FieldURI="calendar:RequiredAttendees"/>
          <t:FieldURI FieldURI="calendar:OptionalAttendees"/>
        </t:AdditionalProperties>
      </m:ItemShape>
      <m:ItemIds>
        <t:ItemId Id="%s"/>
      </m:ItemIds>
    </m:GetItem>`

type calendarViewEnvelope struct {
	Body struct {
		Response struct {
			Message struct {
				Items []struct {
					ItemId     ewsItemId `xml:"ItemId"`
					Subject    string    `xml:"Subject"`
					Start      string    `xml:"Start"`
					End        string    `xml:"End"`
					IsMeeting  bool      `xml:"IsMeeting"`
					MyResponse string    `xml:"MyResponseType"`
				} `xml:"RootFolder>Items>CalendarItem"`
			} `xml:"ResponseMessages>FindItemResponseMessage"`
		} `xml:"FindItemResponse"`
	} `xml:"Body"`
}

type ewsAttendee struct {
	Mailbox struct {
		EmailAddress string `xml:"EmailAddress"`
		RoutingType  string `xml:"RoutingType"`
	} `xml:"Mailbox"`
	ResponseType string `xml:"ResponseType"`
}

type attendeesEnvelope struct {
	Body struct {
		Response struct {
			Message struct {
				Item struct {
					Required []ewsAttendee `xml:"RequiredAttendees>Attendee"`
					Optional []ewsAttendee `xml:"OptionalAttendees>Attendee"`
				} `xml:"Items>CalendarItem"`
			} `xml:"ResponseMessages>GetItemResponseMessage"`
		} `xml:"GetItemResponse"`
	} `xml:"Body"`
}

// FindCalendarItems returns the calendar items of the configured mailbox
// that overlap [start, end), with recurrences expanded (CalendarView).
func FindCalendarItems(ctx context.Context, config *Config, start, end time.Time) ([]CalendarEntry, error) {
	if start.IsZero() || !end.After(start) {
		return nil, errors.New("ews calendar view: a start before the end is required")
	}
	if err := PrepareConfig(config); err != nil {
		return nil, err
	}
	client, err := NewEWSClient(config)
	if err != nil {
		return nil, err
	}
	resp, err := client.SendSOAP(ctx, fmt.Sprintf(findCalendarSOAPBodyFmt, calendarViewMax, ewsDateTime(start), ewsDateTime(end)))
	if err != nil {
		return nil, fmt.Errorf("ews FindItem (calendar): %w", err)
	}
	if err := checkResponse("FindItem", resp); err != nil {
		return nil, err
	}
	return parseCalendarView(resp)
}

func parseCalendarView(body []byte) ([]CalendarEntry, error) {
	var env calendarViewEnvelope
	if err := xml.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("ews FindItem (calendar): parse response: %w", err)
	}
	items := env.Body.Response.Message.Items
	out := make([]CalendarEntry, 0, len(items))
	for _, it := range items {
		s, err1 := parseFlexibleTime(it.Start)
		e, err2 := parseFlexibleTime(it.End)
		if err1 != nil || err2 != nil || it.ItemId.ID == "" {
			continue
		}
		out = append(out, CalendarEntry{
			ID: it.ItemId.ID, ChangeKey: it.ItemId.ChangeKey, Subject: it.Subject,
			Start: s.UTC(), End: e.UTC(), IsMeeting: it.IsMeeting, MyResponse: it.MyResponse,
		})
	}
	return out, nil
}

// RespondToMeeting accepts, tentatively accepts or declines a meeting (the
// attendee's calendar item or meeting request) and sends the response to the
// organizer.
func RespondToMeeting(ctx context.Context, config *Config, item ItemRef, response string) error {
	if item.ID == "" {
		return errors.New("ews meeting response: item id is required")
	}
	element, err := meetingResponseElement(response)
	if err != nil {
		return err
	}
	if err := PrepareConfig(config); err != nil {
		return err
	}
	client, err := NewEWSClient(config)
	if err != nil {
		return err
	}
	ref := fmt.Sprintf(`<t:ReferenceItemId Id="%s"/>`, xmlEscape(item.ID))
	if item.ChangeKey != "" {
		ref = fmt.Sprintf(`<t:ReferenceItemId Id="%s" ChangeKey="%s"/>`, xmlEscape(item.ID), xmlEscape(item.ChangeKey))
	}
	resp, err := client.SendSOAP(ctx, fmt.Sprintf(respondMeetingSOAPBodyFmt, "SendAndSaveCopy", element, ref, "", element))
	if err != nil {
		return fmt.Errorf("ews CreateItem (%s): %w", element, err)
	}
	return checkResponse("CreateItem", resp)
}

// MeetingAttendees returns the attendees of a meeting the configured mailbox
// organizes, with the responses Exchange has recorded.
func MeetingAttendees(ctx context.Context, config *Config, id string) ([]AttendeeResponse, error) {
	if id == "" {
		return nil, errors.New("ews attendees: item id is required")
	}
	if err := PrepareConfig(config); err != nil {
		return nil, err
	}
	client, err := NewEWSClient(config)
	if err != nil {
		return nil, err
	}
	resp, err := client.SendSOAP(ctx, fmt.Sprintf(getAttendeesSOAPBodyFmt, xmlEscape(id)))
	if err != nil {
		return nil, fmt.Errorf("ews GetItem (attendees): %w", err)
	}
	if err := checkResponse("GetItem", resp); err != nil {
		return nil, err
	}
	return parseAttendees(resp)
}

func parseAttendees(body []byte) ([]AttendeeResponse, error) {
	var env attendeesEnvelope
	if err := xml.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("ews GetItem (attendees): parse response: %w", err)
	}
	it := env.Body.Response.Message.Item
	var out []AttendeeResponse
	for _, a := range append(it.Required, it.Optional...) {
		out = append(out, AttendeeResponse{
			Address:     strings.TrimSpace(a.Mailbox.EmailAddress),
			RoutingType: a.Mailbox.RoutingType,
			Response:    a.ResponseType,
		})
	}
	return out, nil
}
