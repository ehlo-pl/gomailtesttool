//go:build !integration

package msgraph

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestFindEvents(t *testing.T) {
	f := &fakeGraphCalendar{}
	c := newTestCalendar(t, f)
	start := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	evs, err := c.FindEvents(context.Background(), start, start.Add(4*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 || evs[0].ID != "EvtA" || evs[0].IsOrganizer || evs[0].Response != "tentativelyAccepted" ||
		!evs[0].Start.Equal(start.Add(time.Hour)) || !evs[1].IsOrganizer || evs[1].Response != "organizer" {
		t.Fatalf("events = %+v", evs)
	}
	q, _ := url.ParseQuery(f.queries[0])
	if q.Get("startDateTime") != "2026-12-15T09:00:00Z" || q.Get("endDateTime") != "2026-12-15T13:00:00Z" || !strings.Contains(q.Get("$select"), "responseStatus") {
		t.Errorf("query = %s", f.queries[0])
	}
	if f.prefer != `outlook.timezone="UTC"` {
		t.Errorf("Prefer = %q", f.prefer)
	}
}

func TestRespondEvent(t *testing.T) {
	f := &fakeGraphCalendar{}
	c := newTestCalendar(t, f)
	if err := c.RespondEvent(context.Background(), "EvtA", "accept"); err != nil {
		t.Fatal(err)
	}
	if len(f.posted) != 1 || !strings.HasSuffix(f.posted[0]["path"].(string), "/users/cl1@contoso.com/events/EvtA/accept") {
		t.Fatalf("posted = %+v", f.posted)
	}
	if send, _ := lowerKeys(f.posted[0])["sendresponse"].(bool); !send {
		t.Errorf("sendResponse not set: %+v", f.posted[0])
	}
	if err := c.RespondEvent(context.Background(), "EvtA", "maybe"); err == nil {
		t.Error("invalid response must be rejected")
	}
}

func TestAttendees(t *testing.T) {
	f := &fakeGraphCalendar{}
	c := newTestCalendar(t, f)
	got, err := c.Attendees(context.Background(), "EvtB")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Address != "op1@contoso.com" || got[0].Response != "accepted" || got[1].Response != "none" {
		t.Fatalf("attendees = %+v", got)
	}
}
