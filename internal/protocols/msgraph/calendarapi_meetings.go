package msgraph

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	abstractions "github.com/microsoft/kiota-abstractions-go"
	"github.com/microsoftgraph/msgraph-sdk-go/models"
	"github.com/microsoftgraph/msgraph-sdk-go/users"
)

// CalendarEntry is one event of a calendar view.
type CalendarEntry struct {
	ID          string    `json:"id"`
	Subject     string    `json:"subject"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	IsOrganizer bool      `json:"is_organizer"`
	// Response is the mailbox's own response: none, organizer,
	// tentativelyAccepted, accepted, declined, notResponded.
	Response string `json:"response"`
}

// AttendeeResponse is the response of one attendee as the organizer's copy
// of a meeting records it.
type AttendeeResponse struct {
	Address  string `json:"address"`
	Response string `json:"response"` // as CalendarEntry.Response
}

// calendarViewMax bounds one FindEvents answer; the windows hybridtest uses
// hold a handful of events.
const calendarViewMax = 100

// FindEvents returns the events of the mailbox that overlap [start, end),
// expanded (calendarView), in UTC.
func (c *Calendar) FindEvents(ctx context.Context, start, end time.Time) ([]CalendarEntry, error) {
	if start.IsZero() || !end.After(start) {
		return nil, errors.New("msgraph calendarView: a start before the end is required")
	}
	headers := abstractions.NewRequestHeaders()
	headers.Add("Prefer", `outlook.timezone="UTC"`)
	cfg := &users.ItemCalendarViewRequestBuilderGetRequestConfiguration{
		Headers: headers,
		QueryParameters: &users.ItemCalendarViewRequestBuilderGetQueryParameters{
			StartDateTime: pointerTo(start.UTC().Format(time.RFC3339)),
			EndDateTime:   pointerTo(end.UTC().Format(time.RFC3339)),
			Select:        []string{"id", "subject", "start", "end", "isOrganizer", "responseStatus"},
			Top:           Int32Ptr(calendarViewMax),
		},
	}
	var events []models.Eventable
	err := retryWithBackoff(ctx, c.config.MaxRetries, c.config.RetryDelay, func() error {
		resp, apiErr := c.client.Users().ByUserId(c.mailbox).CalendarView().Get(ctx, cfg)
		if apiErr == nil && resp != nil {
			events = resp.GetValue()
		}
		return apiErr
	})
	if err != nil {
		return nil, fmt.Errorf("msgraph calendarView of %s: %w", c.mailbox, enrichGraphAPIError(err, nil, "calendarView"))
	}
	out := make([]CalendarEntry, 0, len(events))
	for _, ev := range events {
		s, err1 := parseGraphDateTime(ev.GetStart())
		e, err2 := parseGraphDateTime(ev.GetEnd())
		if err1 != nil || err2 != nil || ev.GetId() == nil {
			continue
		}
		entry := CalendarEntry{ID: *ev.GetId(), Start: s, End: e, Response: responseOf(ev.GetResponseStatus())}
		if ev.GetSubject() != nil {
			entry.Subject = *ev.GetSubject()
		}
		if ev.GetIsOrganizer() != nil {
			entry.IsOrganizer = *ev.GetIsOrganizer()
		}
		out = append(out, entry)
	}
	return out, nil
}

func responseOf(rs models.ResponseStatusable) string {
	if rs == nil || rs.GetResponse() == nil {
		return "none"
	}
	return rs.GetResponse().String()
}

// RespondEvent accepts, tentatively accepts or declines an event the mailbox
// was invited to, and sends the response to the organizer.
func (c *Calendar) RespondEvent(ctx context.Context, id, response string) error {
	if id == "" {
		return errors.New("msgraph respond: event id is required")
	}
	send := true
	item := c.client.Users().ByUserId(c.mailbox).Events().ByEventId(id)
	var call func() error
	switch strings.ToLower(response) {
	case "accept":
		body := users.NewItemEventsItemAcceptPostRequestBody()
		body.SetSendResponse(&send)
		call = func() error { return item.Accept().Post(ctx, body, nil) }
	case "tentative":
		body := users.NewItemEventsItemTentativelyAcceptPostRequestBody()
		body.SetSendResponse(&send)
		call = func() error { return item.TentativelyAccept().Post(ctx, body, nil) }
	case "decline":
		body := users.NewItemEventsItemDeclinePostRequestBody()
		body.SetSendResponse(&send)
		call = func() error { return item.Decline().Post(ctx, body, nil) }
	default:
		return fmt.Errorf("msgraph respond: invalid response %q (accept, tentative, decline)", response)
	}
	if err := retryWithBackoff(ctx, c.config.MaxRetries, c.config.RetryDelay, call); err != nil {
		return fmt.Errorf("msgraph %s event in %s: %w", strings.ToLower(response), c.mailbox, enrichGraphAPIError(err, nil, "respondEvent"))
	}
	return nil
}

// Attendees returns the attendee responses recorded on an event the mailbox
// organizes.
func (c *Calendar) Attendees(ctx context.Context, id string) ([]AttendeeResponse, error) {
	if id == "" {
		return nil, errors.New("msgraph attendees: event id is required")
	}
	cfg := &users.ItemEventsEventItemRequestBuilderGetRequestConfiguration{
		QueryParameters: &users.ItemEventsEventItemRequestBuilderGetQueryParameters{Select: []string{"id", "attendees"}},
	}
	var ev models.Eventable
	err := retryWithBackoff(ctx, c.config.MaxRetries, c.config.RetryDelay, func() error {
		var apiErr error
		ev, apiErr = c.client.Users().ByUserId(c.mailbox).Events().ByEventId(id).Get(ctx, cfg)
		return apiErr
	})
	if err != nil {
		return nil, fmt.Errorf("msgraph get event in %s: %w", c.mailbox, enrichGraphAPIError(err, nil, "getEvent"))
	}
	var out []AttendeeResponse
	if ev == nil {
		return out, nil
	}
	for _, a := range ev.GetAttendees() {
		r := AttendeeResponse{Response: responseOf(a.GetStatus())}
		if em := a.GetEmailAddress(); em != nil && em.GetAddress() != nil {
			r.Address = *em.GetAddress()
		}
		out = append(out, r)
	}
	return out, nil
}
