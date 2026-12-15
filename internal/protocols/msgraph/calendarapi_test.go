//go:build !integration

package msgraph

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/microsoft/kiota-abstractions-go/authentication"
	msgraphsdk "github.com/microsoftgraph/msgraph-sdk-go"
)

type fakeGraphCalendar struct {
	mu      sync.Mutex
	posted  []map[string]any
	deleted []string
	queries []string
	prefer  string
}

// decodeBody reads a JSON request body, gzip-compressed or not (the Kiota
// middleware compresses request bodies).
func decodeBody(t *testing.T, r *http.Request) map[string]any {
	var rd io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			t.Errorf("gzip: %v", err)
			return nil
		}
		rd = zr
	}
	var body map[string]any
	if err := json.NewDecoder(rd).Decode(&body); err != nil {
		t.Errorf("decode body: %v", err)
	}
	return body
}

// lowerKeys lower-cases the top-level keys: the SDK serializes some request
// bodies (getSchedule) with PascalCase property names, which Graph accepts.
func lowerKeys(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[strings.ToLower(k)] = v
	}
	return out
}

func newTestCalendar(t *testing.T, f *fakeGraphCalendar) *Calendar {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/calendar/getSchedule"):
			f.posted = append(f.posted, decodeBody(t, r))
			_, _ = io.WriteString(w, `{"value":[
{"scheduleId":"op1@contoso.com","availabilityView":"0020","scheduleItems":[
 {"status":"busy","subject":"HYB F1 x","location":"Lab","start":{"dateTime":"2026-12-14T20:00:00.0000000","timeZone":"UTC"},"end":{"dateTime":"2026-12-14T21:00:00.0000000","timeZone":"UTC"}}]},
{"scheduleId":"op2@contoso.com","availabilityView":"0010","scheduleItems":[
 {"status":"tentative","start":{"dateTime":"2026-12-14T10:00:00.0000000","timeZone":"UTC"},"end":{"dateTime":"2026-12-14T11:00:00.0000000","timeZone":"UTC"}}]},
{"scheduleId":"gone@contoso.com","error":{"message":"Proxy request failed","responseCode":"ErrorProxyRequestProcessingFailed"}}]}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/events"):
			f.posted = append(f.posted, decodeBody(t, r))
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"AAMkEvent"}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/calendarView"):
			f.queries = append(f.queries, r.URL.RawQuery)
			f.prefer = r.Header.Get("Prefer")
			_, _ = io.WriteString(w, `{"value":[
{"id":"EvtA","subject":"hybridtest meeting abc","isOrganizer":false,"responseStatus":{"response":"tentativelyAccepted"},
 "start":{"dateTime":"2026-12-15T10:00:00.0000000","timeZone":"UTC"},"end":{"dateTime":"2026-12-15T10:30:00.0000000","timeZone":"UTC"}},
{"id":"EvtB","subject":"mine","isOrganizer":true,"responseStatus":{"response":"organizer"},
 "start":{"dateTime":"2026-12-15T11:00:00.0000000","timeZone":"UTC"},"end":{"dateTime":"2026-12-15T12:00:00.0000000","timeZone":"UTC"}}]}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/accept"):
			body := decodeBody(t, r)
			body["path"] = r.URL.Path
			f.posted = append(f.posted, body)
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/events/"):
			f.queries = append(f.queries, r.URL.RawQuery)
			_, _ = io.WriteString(w, `{"id":"EvtB","attendees":[
{"type":"required","emailAddress":{"address":"op1@contoso.com","name":"Op 1"},"status":{"response":"accepted","time":"2026-12-14T10:00:00Z"}},
{"type":"required","emailAddress":{"address":"op2@contoso.com"},"status":{"response":"none","time":"0001-01-01T00:00:00Z"}}]}`)
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/events/"):
			f.deleted = append(f.deleted, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	adapter, err := msgraphsdk.NewGraphRequestAdapter(&authentication.AnonymousAuthenticationProvider{})
	if err != nil {
		t.Fatal(err)
	}
	adapter.SetBaseUrl(srv.URL + "/v1.0")
	cfg := NewConfig()
	cfg.MaxRetries = 0
	return &Calendar{client: msgraphsdk.NewGraphServiceClient(adapter), config: cfg, mailbox: "cl1@contoso.com", log: nil}
}

func TestQuerySchedule(t *testing.T) {
	f := &fakeGraphCalendar{}
	c := newTestCalendar(t, f)
	start := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	res, err := c.QuerySchedule(context.Background(), []string{"op1@contoso.com", "op2@contoso.com", "gone@contoso.com"}, start, start.Add(24*time.Hour), 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 {
		t.Fatalf("results = %d", len(res))
	}
	if !res[0].OK || res[0].DetailLevel != DetailLimitedDetails || res[0].AvailabilityView != "0020" {
		t.Errorf("op1 = %+v", res[0])
	}
	hits := res[0].FindOverlapping(start.Add(20*time.Hour), start.Add(21*time.Hour))
	if len(hits) != 1 || hits[0].Status != "busy" || hits[0].Subject != "HYB F1 x" {
		t.Errorf("hits = %+v", hits)
	}
	if res[1].DetailLevel != DetailAvailabilityOnly || res[1].Items[0].Status != "tentative" {
		t.Errorf("op2 = %+v", res[1])
	}
	if res[2].OK || res[2].ErrorCode != "ErrorProxyRequestProcessingFailed" {
		t.Errorf("gone = %+v", res[2])
	}
	req := lowerKeys(f.posted[0])
	if req["availabilityviewinterval"] != float64(60) {
		t.Errorf("interval = %v", req["availabilityViewInterval"])
	}
	st, _ := req["starttime"].(map[string]any)
	if st["dateTime"] != "2026-12-14T00:00:00" || st["timeZone"] != "UTC" {
		t.Errorf("startTime = %v", st)
	}

	if _, err := c.QuerySchedule(context.Background(), nil, start, start.Add(time.Hour), 0); err == nil {
		t.Error("no schedules accepted")
	}
	if _, err := c.QuerySchedule(context.Background(), []string{"x"}, start, start.Add(time.Hour), 3); err == nil {
		t.Error("bad interval accepted")
	}
}

func TestCreateDeleteEvent(t *testing.T) {
	f := &fakeGraphCalendar{}
	c := newTestCalendar(t, f)
	start := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
	id, err := c.CreateEvent(context.Background(), EventSpec{
		Subject: "HYB F2", Body: "seed", Location: "Lab", Start: start, End: start.Add(time.Hour), ShowAs: "oof"})
	if err != nil {
		t.Fatal(err)
	}
	if id != "AAMkEvent" {
		t.Fatalf("id = %s", id)
	}
	ev := f.posted[0]
	if ev["subject"] != "HYB F2" || ev["showAs"] != "oof" || ev["isReminderOn"] != false {
		t.Errorf("event = %v", ev)
	}
	if _, has := ev["attendees"]; has {
		t.Error("attendees set without request")
	}
	if err := c.DeleteEvent(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if len(f.deleted) != 1 || f.deleted[0] != "AAMkEvent" {
		t.Errorf("deleted = %v", f.deleted)
	}
	if _, err := buildEvent(EventSpec{Subject: "x", Start: start, End: start.Add(time.Hour), ShowAs: "away"}); err == nil {
		t.Error("bad show-as accepted")
	}
	if _, err := buildEvent(EventSpec{Start: start, End: start.Add(time.Hour)}); err == nil {
		t.Error("missing subject accepted")
	}
}
