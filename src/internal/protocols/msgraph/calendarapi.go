package msgraph

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	msgraphsdk "github.com/microsoftgraph/msgraph-sdk-go"
	"github.com/microsoftgraph/msgraph-sdk-go/models"
	"github.com/microsoftgraph/msgraph-sdk-go/users"
)

// Free/busy detail levels as seen by the requester; the same values as the
// ews package (AvailabilityOnly / LimitedDetails of an organization
// relationship).
const (
	DetailNone             = "None"
	DetailAvailabilityOnly = "AvailabilityOnly"
	DetailLimitedDetails   = "LimitedDetails"
)

// ScheduleItem is one busy block of a getSchedule answer.
type ScheduleItem struct {
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Status   string    `json:"status"` // free, tentative, busy, oof, workingElsewhere, unknown
	Subject  string    `json:"subject,omitempty"`
	Location string    `json:"location,omitempty"`
}

// ScheduleResult is the getSchedule answer for one schedule (mailbox).
type ScheduleResult struct {
	Schedule string `json:"schedule"`
	// OK is false when Graph returned an error object for this schedule
	// (for example an on-premises mailbox whose free/busy cannot be
	// retrieved through the hybrid path).
	OK               bool           `json:"ok"`
	ErrorCode        string         `json:"error_code,omitempty"`
	ErrorMessage     string         `json:"error_message,omitempty"`
	AvailabilityView string         `json:"availability_view,omitempty"`
	Items            []ScheduleItem `json:"items,omitempty"`
	DetailLevel      string         `json:"detail_level"`
}

// FindOverlapping returns the items that overlap [start, end).
func (r ScheduleResult) FindOverlapping(start, end time.Time) []ScheduleItem {
	var out []ScheduleItem
	for _, it := range r.Items {
		if it.Start.Before(end) && it.End.After(start) {
			out = append(out, it)
		}
	}
	return out
}

// EventSpec describes an event created by Calendar.CreateEvent.
type EventSpec struct {
	Subject  string
	Body     string // plain text
	Location string
	Start    time.Time
	End      time.Time
	// ShowAs: busy (default), tentative, oof, free, workingElsewhere.
	ShowAs string
	// Attendees turn the event into a meeting; Graph sends the invitations.
	Attendees []string
}

// Calendar is a quiet handle on the calendar of one mailbox (config.Mailbox).
// It needs the Calendars.ReadWrite application permission (Calendars.Read
// for QuerySchedule alone).
type Calendar struct {
	client  *msgraphsdk.GraphServiceClient
	config  *Config
	mailbox string
	log     *slog.Logger
}

// OpenCalendar authenticates with the configured credential.
func OpenCalendar(ctx context.Context, config *Config, log *slog.Logger) (*Calendar, error) {
	if config == nil || config.Mailbox == "" {
		return nil, errors.New("msgraph: mailbox is required")
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	client, err := NewGraphServiceClient(ctx, config, log)
	if err != nil {
		return nil, err
	}
	return &Calendar{client: client, config: config, mailbox: config.Mailbox, log: log}, nil
}

// Mailbox returns the mailbox the handle acts as.
func (c *Calendar) Mailbox() string { return c.mailbox }

// graphWallClockUTC is the dateTime form used with timeZone "UTC".
const graphWallClockUTC = "2006-01-02T15:04:05"

func utcDateTime(t time.Time) models.DateTimeTimeZoneable {
	dt := models.NewDateTimeTimeZone()
	dt.SetDateTime(pointerTo(t.UTC().Format(graphWallClockUTC)))
	dt.SetTimeZone(pointerTo("UTC"))
	return dt
}

// QuerySchedule calls POST /users/{mailbox}/calendar/getSchedule for the
// given schedules over [start, end). intervalMinutes defaults to 30. A
// request-level failure is returned as error; per-schedule errors are
// reported in the results (OK=false).
func (c *Calendar) QuerySchedule(ctx context.Context, schedules []string, start, end time.Time, intervalMinutes int) ([]ScheduleResult, error) {
	if len(schedules) == 0 {
		return nil, errors.New("msgraph getSchedule: at least one schedule is required")
	}
	if start.IsZero() || !end.After(start) {
		return nil, errors.New("msgraph getSchedule: a start before the end is required")
	}
	if intervalMinutes == 0 {
		intervalMinutes = 30
	}
	if intervalMinutes < 5 || intervalMinutes > 1440 {
		return nil, fmt.Errorf("msgraph getSchedule: interval %d out of range (5-1440)", intervalMinutes)
	}
	body := users.NewItemCalendarGetSchedulePostRequestBody()
	body.SetSchedules(schedules)
	body.SetStartTime(utcDateTime(start))
	body.SetEndTime(utcDateTime(end))
	body.SetAvailabilityViewInterval(Int32Ptr(int32(intervalMinutes)))

	var info []models.ScheduleInformationable
	err := retryWithBackoff(ctx, c.config.MaxRetries, c.config.RetryDelay, func() error {
		resp, apiErr := c.client.Users().ByUserId(c.mailbox).Calendar().GetSchedule().PostAsGetSchedulePostResponse(ctx, body, nil)
		if apiErr == nil && resp != nil {
			info = resp.GetValue()
		}
		return apiErr
	})
	if err != nil {
		return nil, fmt.Errorf("msgraph getSchedule as %s: %w", c.mailbox, enrichGraphAPIError(err, nil, "getSchedule"))
	}
	return scheduleResults(info), nil
}

// scheduleResults converts the SDK models.
func scheduleResults(info []models.ScheduleInformationable) []ScheduleResult {
	out := make([]ScheduleResult, 0, len(info))
	for _, si := range info {
		r := ScheduleResult{DetailLevel: DetailNone}
		if si.GetScheduleId() != nil {
			r.Schedule = *si.GetScheduleId()
		}
		if e := si.GetError(); e != nil {
			if e.GetResponseCode() != nil {
				r.ErrorCode = *e.GetResponseCode()
			}
			if e.GetMessage() != nil {
				r.ErrorMessage = *e.GetMessage()
			}
			if r.ErrorCode == "" {
				r.ErrorCode = "Error"
			}
			out = append(out, r)
			continue
		}
		r.OK = true
		r.DetailLevel = DetailAvailabilityOnly
		if si.GetAvailabilityView() != nil {
			r.AvailabilityView = *si.GetAvailabilityView()
		}
		for _, it := range si.GetScheduleItems() {
			s, err1 := parseGraphDateTime(it.GetStart())
			e, err2 := parseGraphDateTime(it.GetEnd())
			if err1 != nil || err2 != nil {
				continue
			}
			item := ScheduleItem{Start: s, End: e, Status: "unknown"}
			if it.GetStatus() != nil {
				item.Status = it.GetStatus().String()
			}
			if it.GetSubject() != nil {
				item.Subject = *it.GetSubject()
			}
			if it.GetLocation() != nil {
				item.Location = *it.GetLocation()
			}
			if item.Subject != "" || item.Location != "" {
				r.DetailLevel = DetailLimitedDetails
			}
			r.Items = append(r.Items, item)
		}
		out = append(out, r)
	}
	return out
}

var showAsStatus = map[string]models.FreeBusyStatus{
	"":                 models.BUSY_FREEBUSYSTATUS,
	"busy":             models.BUSY_FREEBUSYSTATUS,
	"tentative":        models.TENTATIVE_FREEBUSYSTATUS,
	"oof":              models.OOF_FREEBUSYSTATUS,
	"free":             models.FREE_FREEBUSYSTATUS,
	"workingelsewhere": models.WORKINGELSEWHERE_FREEBUSYSTATUS,
}

// buildEvent converts an EventSpec into the SDK model.
func buildEvent(spec EventSpec) (models.Eventable, error) {
	if strings.TrimSpace(spec.Subject) == "" {
		return nil, errors.New("msgraph event: subject is required")
	}
	if spec.Start.IsZero() || !spec.End.After(spec.Start) {
		return nil, errors.New("msgraph event: a start before the end is required")
	}
	status, ok := showAsStatus[strings.ToLower(spec.ShowAs)]
	if !ok {
		return nil, fmt.Errorf("msgraph event: unknown show-as %q", spec.ShowAs)
	}
	ev := models.NewEvent()
	ev.SetSubject(pointerTo(spec.Subject))
	ev.SetStart(utcDateTime(spec.Start))
	ev.SetEnd(utcDateTime(spec.End))
	ev.SetShowAs(&status)
	ev.SetIsReminderOn(pointerTo(false))
	if spec.Body != "" {
		b := models.NewItemBody()
		ct := models.TEXT_BODYTYPE
		b.SetContentType(&ct)
		b.SetContent(pointerTo(spec.Body))
		ev.SetBody(b)
	}
	if spec.Location != "" {
		loc := models.NewLocation()
		loc.SetDisplayName(pointerTo(spec.Location))
		ev.SetLocation(loc)
	}
	if len(spec.Attendees) > 0 {
		ev.SetAttendees(createAttendees(spec.Attendees, models.REQUIRED_ATTENDEETYPE))
	}
	return ev, nil
}

// CreateEvent creates an event in the mailbox calendar and returns its id.
func (c *Calendar) CreateEvent(ctx context.Context, spec EventSpec) (string, error) {
	ev, err := buildEvent(spec)
	if err != nil {
		return "", err
	}
	var created models.Eventable
	err = retryWithBackoff(ctx, c.config.MaxRetries, c.config.RetryDelay, func() error {
		var apiErr error
		created, apiErr = c.client.Users().ByUserId(c.mailbox).Events().Post(ctx, ev, nil)
		return apiErr
	})
	if err != nil {
		return "", fmt.Errorf("msgraph create event in %s: %w", c.mailbox, enrichGraphAPIError(err, nil, "createEvent"))
	}
	if created == nil || created.GetId() == nil {
		return "", errors.New("msgraph create event: no id returned")
	}
	return *created.GetId(), nil
}

// DeleteEvent deletes an event (for a meeting the organizer deletes, Graph
// sends cancellations).
func (c *Calendar) DeleteEvent(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("msgraph delete event: id is required")
	}
	err := retryWithBackoff(ctx, c.config.MaxRetries, c.config.RetryDelay, func() error {
		return c.client.Users().ByUserId(c.mailbox).Events().ByEventId(id).Delete(ctx, nil)
	})
	if err != nil {
		return fmt.Errorf("msgraph delete event in %s: %w", c.mailbox, enrichGraphAPIError(err, nil, "deleteEvent"))
	}
	return nil
}
