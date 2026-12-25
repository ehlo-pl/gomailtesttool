package ews

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Free/busy detail levels as seen by the requester. They mirror the
// FreeBusyAccessLevel of an organization relationship (AvailabilityOnly,
// LimitedDetails) and are derived from what the response contains.
const (
	DetailNone             = "None"             // the request failed or returned no view
	DetailAvailabilityOnly = "AvailabilityOnly" // events carry times and status only
	DetailLimitedDetails   = "LimitedDetails"   // events also carry subject and/or location
)

// AvailabilityRequest describes one GetUserAvailability call.
type AvailabilityRequest struct {
	Mailboxes []string
	Start     time.Time
	End       time.Time
	// IntervalMinutes is the merged free/busy interval (5-1440, default 30).
	IntervalMinutes int
	// View is the EWS RequestedView: "Detailed" (default, asks for subject
	// and location where permitted), "FreeBusy" or "DetailedMerged".
	View string
}

// AvailabilityEvent is one calendar event of a free/busy view.
type AvailabilityEvent struct {
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Status   string    `json:"status"` // FreeBusyStatus* constant
	Subject  string    `json:"subject,omitempty"`
	Location string    `json:"location,omitempty"`
}

// MailboxAvailability is the result for one requested mailbox.
type MailboxAvailability struct {
	Mailbox string `json:"mailbox"`
	// OK is false when Exchange returned an error for this mailbox (for
	// example ErrorFreeBusyGenerationFailed or ErrorProxyRequestProcessingFailed
	// on a broken cross-premises path).
	OK           bool                `json:"ok"`
	ErrorCode    string              `json:"error_code,omitempty"`
	ErrorMessage string              `json:"error_message,omitempty"`
	Merged       string              `json:"merged,omitempty"`
	Events       []AvailabilityEvent `json:"events,omitempty"`
	DetailLevel  string              `json:"detail_level"`
}

// availabilityViewSOAPBodyFmt is getFreeBusySOAPBodyFmt with a selectable
// RequestedView. Args: mailbox data XML, start, end, interval, view.
const availabilityViewSOAPBodyFmt = `    <m:GetUserAvailabilityRequest>
      <t:TimeZone>
        <t:Bias>0</t:Bias>
        <t:StandardTime>
          <t:Bias>0</t:Bias>
          <t:Time>00:00:00</t:Time>
          <t:DayOrder>1</t:DayOrder>
          <t:Month>1</t:Month>
          <t:DayOfWeek>Sunday</t:DayOfWeek>
        </t:StandardTime>
        <t:DaylightTime>
          <t:Bias>0</t:Bias>
          <t:Time>00:00:00</t:Time>
          <t:DayOrder>1</t:DayOrder>
          <t:Month>7</t:Month>
          <t:DayOfWeek>Sunday</t:DayOfWeek>
        </t:DaylightTime>
      </t:TimeZone>
      <m:MailboxDataArray>
%s      </m:MailboxDataArray>
      <t:FreeBusyViewOptions>
        <t:TimeWindow>
          <t:StartTime>%s</t:StartTime>
          <t:EndTime>%s</t:EndTime>
        </t:TimeWindow>
        <t:MergedFreeBusyIntervalInMinutes>%d</t:MergedFreeBusyIntervalInMinutes>
        <t:RequestedView>%s</t:RequestedView>
      </t:FreeBusyViewOptions>
    </m:GetUserAvailabilityRequest>`

type availabilityEnvelope struct {
	Body struct {
		Response struct {
			Responses []struct {
				ResponseMessage struct {
					ResponseClass string `xml:"ResponseClass,attr"`
					ResponseCode  string `xml:"ResponseCode"`
					MessageText   string `xml:"MessageText"`
				} `xml:"ResponseMessage"`
				View struct {
					Type   string `xml:"FreeBusyViewType"`
					Merged string `xml:"MergedFreeBusy"`
					Events []struct {
						StartTime string `xml:"StartTime"`
						EndTime   string `xml:"EndTime"`
						BusyType  string `xml:"BusyType"`
						Details   *struct {
							Subject  string `xml:"Subject"`
							Location string `xml:"Location"`
						} `xml:"CalendarEventDetails"`
					} `xml:"CalendarEventArray>CalendarEvent"`
				} `xml:"FreeBusyView"`
			} `xml:"FreeBusyResponseArray>FreeBusyResponse"`
		} `xml:"GetUserAvailabilityResponse"`
	} `xml:"Body"`
}

// validViews are the RequestedView values accepted by AvailabilityRequest.
var validViews = map[string]string{
	"detailed":       "Detailed",
	"detailedmerged": "DetailedMerged",
	"freebusy":       "FreeBusy",
	"freebusymerged": "FreeBusyMerged",
}

// buildAvailabilityBody returns the GetUserAvailability request body.
func buildAvailabilityBody(req AvailabilityRequest) (string, error) {
	if len(req.Mailboxes) == 0 {
		return "", errors.New("ews availability: at least one mailbox is required")
	}
	if req.Start.IsZero() || req.End.IsZero() || !req.End.After(req.Start) {
		return "", errors.New("ews availability: a start before the end is required")
	}
	interval := req.IntervalMinutes
	if interval == 0 {
		interval = 30
	}
	if interval < 5 || interval > 1440 {
		return "", fmt.Errorf("ews availability: interval %d out of range (5-1440)", interval)
	}
	view := "Detailed"
	if req.View != "" {
		v, ok := validViews[strings.ToLower(req.View)]
		if !ok {
			return "", fmt.Errorf("ews availability: unknown view %q", req.View)
		}
		view = v
	}
	return fmt.Sprintf(availabilityViewSOAPBodyFmt, buildMailboxDataXML(req.Mailboxes),
		ewsDateTime(req.Start), ewsDateTime(req.End), interval, view), nil
}

// parseAvailability turns a GetUserAvailability response into one result per
// requested mailbox, in request order.
func parseAvailability(body []byte, mailboxes []string) ([]MailboxAvailability, error) {
	var env availabilityEnvelope
	if err := xml.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("ews availability: parse response: %w", err)
	}
	responses := env.Body.Response.Responses
	if len(responses) == 0 {
		if err := checkResponse("GetUserAvailability", body); err != nil {
			return nil, err
		}
		return nil, errors.New("ews availability: no FreeBusyResponse in reply")
	}
	out := make([]MailboxAvailability, 0, len(responses))
	for i, r := range responses {
		res := MailboxAvailability{DetailLevel: DetailNone}
		if i < len(mailboxes) {
			res.Mailbox = mailboxes[i]
		}
		if r.ResponseMessage.ResponseClass != "Success" {
			res.ErrorCode = r.ResponseMessage.ResponseCode
			res.ErrorMessage = r.ResponseMessage.MessageText
			out = append(out, res)
			continue
		}
		res.OK = true
		res.Merged = r.View.Merged
		res.DetailLevel = DetailAvailabilityOnly
		for _, e := range r.View.Events {
			start, err1 := parseFlexibleTime(e.StartTime)
			end, err2 := parseFlexibleTime(e.EndTime)
			if err1 != nil || err2 != nil {
				continue
			}
			ev := AvailabilityEvent{Start: start.UTC(), End: end.UTC(), Status: mapFreeBusyStatus(e.BusyType)}
			if e.Details != nil {
				ev.Subject = e.Details.Subject
				ev.Location = e.Details.Location
				if ev.Subject != "" || ev.Location != "" {
					res.DetailLevel = DetailLimitedDetails
				}
			}
			res.Events = append(res.Events, ev)
		}
		out = append(out, res)
	}
	return out, nil
}

// QueryAvailability runs GetUserAvailability as the configured credentials
// and returns structured results without printing anything. A transport or
// request-level failure is returned as error; per-mailbox failures are
// reported in the results (OK=false).
func QueryAvailability(ctx context.Context, config *Config, req AvailabilityRequest) ([]MailboxAvailability, error) {
	if err := PrepareConfig(config); err != nil {
		return nil, err
	}
	body, err := buildAvailabilityBody(req)
	if err != nil {
		return nil, err
	}
	client, err := NewEWSClient(config)
	if err != nil {
		return nil, err
	}
	resp, err := client.SendSOAPAction(ctx, body, soapActionGetUserAvailability)
	if err != nil {
		return nil, fmt.Errorf("ews GetUserAvailability: %w", err)
	}
	if bytes.Contains(resp, []byte("Fault>")) {
		if err := checkResponse("GetUserAvailability", resp); err != nil {
			return nil, err
		}
	}
	return parseAvailability(resp, req.Mailboxes)
}

// FindOverlapping returns the events that overlap [start, end).
func (m MailboxAvailability) FindOverlapping(start, end time.Time) []AvailabilityEvent {
	var out []AvailabilityEvent
	for _, e := range m.Events {
		if e.Start.Before(end) && e.End.After(start) {
			out = append(out, e)
		}
	}
	return out
}
