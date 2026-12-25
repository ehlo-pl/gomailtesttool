package suite

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/config"
	"github.com/ehlo-pl/gomailtesttool/internal/common/probe"
)

// Free/busy tests: one appointment is seeded in the first on-premises and
// the first cloud mailbox; then
//
//	freebusy.<cl0>-sees-<op0>: the cloud mailbox queries the on-premises seed (cross)
//	freebusy.<op0>-sees-<cl0>: the on-premises mailbox queries the cloud seed (cross)
//	freebusy.<op1>-sees-<op0>: a second on-premises mailbox, same seed (baseline)
//	freebusy.<cl1>-sees-<cl0>: a second cloud mailbox, same seed (baseline)
//
// The seeds are deleted at the end.
type fbQuery struct {
	spec   Spec
	viewer *config.Mailbox
	owner  *config.Mailbox
}

func freeBusyQueries(p *config.Plan) []fbQuery {
	op0, cl0 := p.OnPrem[0], p.Cloud[0]
	q := func(viewer, owner *config.Mailbox, cross bool, name string) fbQuery {
		return fbQuery{
			spec: Spec{ID: "freebusy." + viewer.Name + "-sees-" + owner.Name, Suite: config.SuiteFreeBusy, Cross: cross,
				Name: name + ": " + viewer.Address + " reads " + owner.Address},
			viewer: viewer, owner: owner,
		}
	}
	out := []fbQuery{
		q(cl0, op0, true, "Free/busy Exchange Online → on-premises"),
		q(op0, cl0, true, "Free/busy on-premises → Exchange Online"),
	}
	if len(p.OnPrem) > 1 {
		out = append(out, q(p.OnPrem[1], op0, false, "Free/busy inside on-premises (baseline)"))
	}
	if len(p.Cloud) > 1 {
		out = append(out, q(p.Cloud[1], cl0, false, "Free/busy inside Exchange Online (baseline)"))
	}
	return out
}

func freeBusySpecs(p *config.Plan) []Spec {
	qs := freeBusyQueries(p)
	out := make([]Spec, len(qs))
	for i, q := range qs {
		out[i] = q.spec
	}
	return out
}

type seeded struct {
	cal     Calendar
	id      string
	subject string
	err     error
}

func runFreeBusy(ctx context.Context, r *Runner, specs []Spec) []Result {
	want := map[string]bool{}
	for _, s := range specs {
		want[s.ID] = true
	}
	var queries []fbQuery
	owners := map[string]*config.Mailbox{}
	for _, q := range freeBusyQueries(r.Plan) {
		if want[q.spec.ID] {
			queries = append(queries, q)
			owners[q.owner.Name] = q.owner
		}
	}

	fb := r.Plan.FreeBusy
	slotStart := r.now().UTC().Truncate(time.Hour).Add(time.Hour + fb.Offset)
	slotEnd := slotStart.Add(fb.Duration)

	// Seed one appointment per owner.
	seeds := map[string]*seeded{}
	for name, owner := range owners {
		s := &seeded{}
		seeds[name] = s
		token, err := probe.NewToken()
		if err != nil {
			s.err = err
			continue
		}
		s.subject = "hybridtest free/busy " + token[:12]
		s.cal, s.err = r.Backend.Calendar(ctx, owner)
		if s.err != nil {
			continue
		}
		s.id, s.err = s.cal.CreateSeed(ctx, Seed{
			Subject: s.subject,
			Body:    "Created by hybridtest to check free/busy across Exchange on-premises and Exchange Online. It is deleted when the test ends.",
			Start:   slotStart, End: slotEnd,
		})
	}
	defer func() {
		// Clean up with a fresh context so an interrupted run still removes its seeds.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		for name, s := range seeds {
			if s.id == "" {
				continue
			}
			if err := s.cal.DeleteSeed(cctx, s.id); err != nil {
				r.log().Warn("could not delete the seeded appointment", "mailbox", name, "subject", s.subject, "error", err)
			}
		}
	}()

	return parallel(specsOf(queries), func(sp Spec) Result {
		var q fbQuery
		for _, x := range queries {
			if x.spec.ID == sp.ID {
				q = x
			}
		}
		start := r.now()
		res := newResult(sp, start)
		res.Evidence["slot_start"] = slotStart
		res.Evidence["slot_end"] = slotEnd
		s := seeds[q.owner.Name]
		res.step("seed appointment %q in %s, %s – %s UTC", s.subject, q.owner.Address, slotStart.Format("2006-01-02 15:04"), slotEnd.Format("15:04"))
		if s.err != nil {
			res.set(Fail, "could not create the appointment in %s: %s", q.owner.Address, errText(s.err))
			return r.finish(res, start)
		}
		queryFreeBusy(ctx, r, res, q, s, slotStart, slotEnd)
		return r.finish(res, start)
	})
}

func specsOf(qs []fbQuery) []Spec {
	out := make([]Spec, len(qs))
	for i, q := range qs {
		out[i] = q.spec
	}
	return out
}

func queryFreeBusy(ctx context.Context, r *Runner, res *Result, q fbQuery, s *seeded, slotStart, slotEnd time.Time) {
	fb := r.Plan.FreeBusy
	cal, err := r.Backend.Calendar(ctx, q.viewer)
	if err != nil {
		res.set(Fail, "cannot open %s: %s", q.viewer.Address, errText(err))
		return
	}
	var last string
	for attempt := 1; attempt <= fb.Attempts; attempt++ {
		if attempt > 1 {
			if err := r.sleep(ctx, fb.Wait); err != nil {
				break
			}
		}
		res.step("attempt %d: %s queries the free/busy of %s", attempt, q.viewer.Address, q.owner.Address)
		avs, err := cal.Availability(ctx, []string{q.owner.Address}, slotStart.Add(-time.Hour), slotEnd.Add(time.Hour))
		if err != nil {
			last = "query failed: " + errText(err)
			res.step("%s", last)
			continue
		}
		av, ok := pick(avs, q.owner.Address)
		if !ok {
			last = "no answer for " + q.owner.Address
			res.step("%s", last)
			continue
		}
		if !av.OK {
			last = fmt.Sprintf("Exchange returned %s: %s", av.ErrorCode, av.ErrorMessage)
			res.Evidence["error_code"] = av.ErrorCode
			res.step("%s", last)
			continue
		}
		hits := overlapping(av.Events, slotStart, slotEnd)
		res.Evidence["detail_level"] = av.DetailLevel
		res.Evidence["events_in_window"] = len(av.Events)
		if len(hits) == 0 {
			last = fmt.Sprintf("the seeded slot is not shown as busy (%d event(s) in the window)", len(av.Events))
			res.step("%s", last)
			continue
		}
		hit := hits[0]
		for _, h := range hits { // the seed itself, when its subject is visible
			if strings.EqualFold(h.Subject, s.subject) {
				hit = h
				break
			}
		}
		judgeFreeBusy(r, res, q, s, av, hit)
		return
	}
	res.set(Fail, "%s", last)
}

func judgeFreeBusy(r *Runner, res *Result, q fbQuery, s *seeded, av Availability, hit Event) {
	res.Evidence["status"] = hit.Status
	if hit.Subject != "" {
		res.Evidence["subject"] = hit.Subject
	}
	status := Pass
	var notes []string
	if hit.Status != "busy" {
		status = Fail
		notes = append(notes, "slot shown as "+hit.Status+", expected busy")
	}
	if hit.Subject != "" && !strings.EqualFold(hit.Subject, s.subject) {
		notes = append(notes, fmt.Sprintf("subject shown as %q", hit.Subject))
	}
	if want := r.Plan.Expect.FreeBusyDetail; q.spec.Cross && want != "" && av.DetailLevel != want {
		status = Worst(status, Warn)
		notes = append(notes, fmt.Sprintf("detail level %s, expected %s (organization relationship FreeBusyAccessLevel)", av.DetailLevel, want))
	}
	msg := fmt.Sprintf("seeded slot shown as %s, detail level %s", hit.Status, av.DetailLevel)
	if len(notes) > 0 {
		msg += "; " + strings.Join(notes, "; ")
	}
	res.set(status, "%s", msg)
}

func pick(avs []Availability, addr string) (Availability, bool) {
	for _, a := range avs {
		if strings.EqualFold(a.Mailbox, addr) {
			return a, true
		}
	}
	if len(avs) == 1 && avs[0].Mailbox == "" {
		return avs[0], true
	}
	return Availability{}, false
}

// overlapping returns the busy-like events overlapping [start, end); free
// blocks are ignored.
func overlapping(evs []Event, start, end time.Time) []Event {
	var out []Event
	for _, e := range evs {
		if e.Status == "free" {
			continue
		}
		if e.Start.Before(end) && e.End.After(start) {
			out = append(out, e)
		}
	}
	return out
}
