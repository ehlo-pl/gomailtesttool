// Package suite holds the hybrid test suites (discovery, access, mail flow,
// free/busy) and the runner. Tests talk to the mail systems only through the
// Backend interface, so they can be unit-tested with fakes.
package suite

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/config"
	"github.com/ehlo-pl/gomailtesttool/internal/common/fetch"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/ews"
)

// Status is the outcome of one test.
type Status string

// Test outcomes, from best to worst.
const (
	Pass Status = "pass"
	Skip Status = "skip"
	Warn Status = "warn" // works, but degraded (slow delivery, unexpected detail level)
	Fail Status = "fail"
)

// rank orders statuses from best to worst.
func (s Status) rank() int {
	switch s {
	case Pass:
		return 0
	case Skip:
		return 1
	case Warn:
		return 2
	}
	return 3
}

// Worst returns the worse of two statuses.
func Worst(a, b Status) Status {
	if b.rank() > a.rank() {
		return b
	}
	return a
}

// Spec identifies a test before it runs.
type Spec struct {
	ID    string `json:"id"`
	Suite string `json:"suite"`
	Name  string `json:"name"`
	// Cross marks a test whose path crosses the premises boundary (the
	// hybrid path); other tests are baselines inside one premises or tests
	// of one side only.
	Cross bool `json:"cross"`
}

// Result is the outcome of one test.
type Result struct {
	Spec
	Status   Status         `json:"status"`
	Message  string         `json:"message"`
	Started  time.Time      `json:"started"`
	Duration time.Duration  `json:"duration_ns"`
	Steps    []string       `json:"steps,omitempty"`
	Evidence map[string]any `json:"evidence,omitempty"`
}

// Seconds returns the duration in seconds.
func (r *Result) Seconds() float64 { return r.Duration.Seconds() }

func newResult(s Spec, now time.Time) *Result {
	return &Result{Spec: s, Started: now, Evidence: map[string]any{}}
}

func (r *Result) step(format string, args ...any) {
	r.Steps = append(r.Steps, fmt.Sprintf(format, args...))
}

func (r *Result) set(st Status, format string, args ...any) {
	r.Status = st
	r.Message = fmt.Sprintf(format, args...)
}

// Availability is a normalized free/busy answer for one mailbox.
type Availability struct {
	Mailbox      string
	OK           bool
	ErrorCode    string
	ErrorMessage string
	DetailLevel  string // config.DetailAvailabilityOnly / LimitedDetails, or "None"
	Events       []Event
}

// Event is one busy block; Status is lower case (busy, tentative, oof, free,
// workingelsewhere).
type Event struct {
	Start, End time.Time
	Status     string
	Subject    string
}

// Seed is an appointment created to be found by free/busy queries, or a
// meeting when Attendees is set (invitations are sent).
type Seed struct {
	Subject   string
	Body      string
	Start     time.Time
	End       time.Time
	Attendees []string
}

// Meeting responses, normalized from EWS ResponseType and Graph
// responseStatus.
const (
	RespNone      = "none"
	RespOrganizer = "organizer"
	RespTentative = "tentative"
	RespAccepted  = "accepted"
	RespDeclined  = "declined"
)

// CalendarItem is one item of a calendar view; Response is the mailbox's
// own response (Resp*).
type CalendarItem struct {
	ID        string
	ChangeKey string
	Subject   string
	Start     time.Time
	End       time.Time
	Response  string
}

// AttendeeStatus is an attendee's response as the organizer sees it.
type AttendeeStatus struct {
	Address  string
	Response string // Resp*
}

// Calendar is the calendar of one test mailbox.
type Calendar interface {
	CreateSeed(ctx context.Context, s Seed) (string, error)
	DeleteSeed(ctx context.Context, id string) error
	// Availability queries the free/busy of targets as this mailbox.
	Availability(ctx context.Context, targets []string, start, end time.Time) ([]Availability, error)
	// FindItems lists the calendar items overlapping [start, end).
	FindItems(ctx context.Context, start, end time.Time) ([]CalendarItem, error)
	// Respond answers a meeting invitation: accept, tentative or decline.
	Respond(ctx context.Context, item CalendarItem, response string) error
	// Attendees returns the responses recorded on a meeting this mailbox
	// organizes.
	Attendees(ctx context.Context, id string) ([]AttendeeStatus, error)
}

// Backend opens sessions to the mail systems.
type Backend interface {
	// Logon verifies that the mailbox can be opened with its credentials.
	Logon(ctx context.Context, mb *config.Mailbox) error
	// Autodiscover queries the on-premises Autodiscover endpoint of the
	// endpoint "as" (with its credentials) for email.
	Autodiscover(ctx context.Context, as *config.Mailbox, email string) (*ews.AutodiscoverResult, error)
	// CloudAutodiscover resolves email with the anonymous Autodiscover v2
	// endpoint on host, with the network settings of "as".
	CloudAutodiscover(ctx context.Context, as *config.Mailbox, host, email string) (*ews.AutodiscoverV2Result, error)
	Sender(ctx context.Context, ep *config.Endpoint) (send.Sender, error)
	Fetcher(ctx context.Context, ep *config.Endpoint) (fetch.Session, error)
	Calendar(ctx context.Context, mb *config.Mailbox) (Calendar, error)
}

// Runner runs the selected tests of a plan.
type Runner struct {
	Plan    *config.Plan
	Backend Backend
	Log     *slog.Logger
	// Select, when set, limits the run to the tests it accepts.
	Select func(Spec) bool
	// Progress, when set, is called after each finished test (serialized).
	Progress func(Result)

	// Now and Sleep are replaceable for tests.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error

	mu sync.Mutex
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) sleep(ctx context.Context, d time.Duration) error {
	if r.Sleep != nil {
		return r.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (r *Runner) log() *slog.Logger {
	if r.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return r.Log
}

func (r *Runner) finish(res *Result, start time.Time) Result {
	res.Duration = r.now().Sub(start)
	if res.Status == "" {
		res.Status = Pass
	}
	if r.Progress != nil {
		r.mu.Lock()
		r.Progress(*res)
		r.mu.Unlock()
	}
	return *res
}

// suiteImpl lists and runs the tests of one suite.
type suiteImpl struct {
	name  string
	specs func(p *config.Plan) []Spec
	run   func(ctx context.Context, r *Runner, specs []Spec) []Result
}

func suites() []suiteImpl {
	return []suiteImpl{
		{config.SuiteDiscovery, discoverySpecs, runDiscovery},
		{config.SuiteAccess, accessSpecs, runAccess},
		{config.SuiteMailflow, mailflowSpecs, runMailflow},
		{config.SuiteFreeBusy, freeBusySpecs, runFreeBusy},
		{config.SuiteMeetings, meetingSpecs, runMeetings},
	}
}

// List returns the tests of the plan's enabled suites, filtered by sel.
func List(p *config.Plan, sel func(Spec) bool) []Spec {
	var out []Spec
	for _, s := range suites() {
		if !p.HasSuite(s.name) {
			continue
		}
		for _, sp := range s.specs(p) {
			if sel == nil || sel(sp) {
				out = append(out, sp)
			}
		}
	}
	return out
}

// Run runs the selected tests. Discovery and access run first; mail flow,
// free/busy and meetings then run concurrently (they wait for deliveries).
// The results are returned in list order.
func (r *Runner) Run(ctx context.Context) []Result {
	order := map[string]int{}
	for i, sp := range List(r.Plan, r.Select) {
		order[sp.ID] = i
	}
	var results []Result
	var mu sync.Mutex
	runSuite := func(s suiteImpl) {
		var specs []Spec
		for _, sp := range s.specs(r.Plan) {
			if _, ok := order[sp.ID]; ok {
				specs = append(specs, sp)
			}
		}
		if len(specs) == 0 {
			return
		}
		r.log().Info("suite started", "suite", s.name, "tests", len(specs))
		res := s.run(ctx, r, specs)
		mu.Lock()
		results = append(results, res...)
		mu.Unlock()
	}
	all := suites()
	for _, s := range all[:2] {
		if r.Plan.HasSuite(s.name) {
			runSuite(s)
		}
	}
	var wg sync.WaitGroup
	for _, s := range all[2:] {
		if !r.Plan.HasSuite(s.name) {
			continue
		}
		wg.Add(1)
		go func(s suiteImpl) {
			defer wg.Done()
			runSuite(s)
		}(s)
	}
	wg.Wait()
	sort.SliceStable(results, func(i, j int) bool { return order[results[i].ID] < order[results[j].ID] })
	return results
}

// Overall returns the worst status of the results (Pass for none).
func Overall(results []Result) Status {
	st := Pass
	for _, r := range results {
		st = Worst(st, r.Status)
	}
	return st
}

// Counts returns the number of results per status.
func Counts(results []Result) map[Status]int {
	c := map[Status]int{}
	for _, r := range results {
		c[r.Status]++
	}
	return c
}

// MatchSelector builds a selector from test ID patterns: an exact ID, a
// prefix ending in '*' or '.', or a suite name.
func MatchSelector(patterns []string) func(Spec) bool {
	if len(patterns) == 0 {
		return nil
	}
	return func(s Spec) bool {
		for _, p := range patterns {
			p = strings.ToLower(strings.TrimSpace(p))
			switch {
			case p == s.ID || p == s.Suite:
				return true
			case strings.HasSuffix(p, "*") && strings.HasPrefix(s.ID, strings.TrimSuffix(p, "*")):
				return true
			case strings.HasSuffix(p, ".") && strings.HasPrefix(s.ID, p):
				return true
			}
		}
		return false
	}
}

// parallel runs fn for every spec concurrently and returns the results in
// spec order.
func parallel(specs []Spec, fn func(Spec) Result) []Result {
	out := make([]Result, len(specs))
	var wg sync.WaitGroup
	for i, sp := range specs {
		wg.Add(1)
		go func(i int, sp Spec) {
			defer wg.Done()
			out[i] = fn(sp)
		}(i, sp)
	}
	wg.Wait()
	return out
}

// errText shortens an error for a message.
func errText(err error) string {
	if err == nil {
		return ""
	}
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > 400 {
		s = s[:400] + "…"
	}
	return s
}
