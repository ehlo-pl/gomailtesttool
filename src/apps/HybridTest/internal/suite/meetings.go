package suite

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/config"
	"github.com/ehlo-pl/gomailtesttool/internal/common/probe"
)

// Meeting tests: an organizer invites an attendee on the other side; the
// invitation must show up in the attendee's calendar (Calendar Attendant),
// the attendee accepts, and the acceptance must reach the organizer.
//
//	meetings.<op0>-invites-<cl0>, meetings.<cl0>-invites-<op0> (cross)
//	meetings.<op0>-invites-<op1>, meetings.<cl0>-invites-<cl1> (baseline)
type meetingCase struct {
	spec      Spec
	organizer *config.Mailbox
	attendee  *config.Mailbox
}

func meetingCases(p *config.Plan) []meetingCase {
	op0, cl0 := p.OnPrem[0], p.Cloud[0]
	c := func(org, att *config.Mailbox, cross bool, name string) meetingCase {
		return meetingCase{
			spec: Spec{ID: "meetings." + org.Name + "-invites-" + att.Name, Suite: config.SuiteMeetings, Cross: cross,
				Name: name + ": " + org.Address + " invites " + att.Address},
			organizer: org, attendee: att,
		}
	}
	out := []meetingCase{
		c(op0, cl0, true, "Meeting on-premises → Exchange Online"),
		c(cl0, op0, true, "Meeting Exchange Online → on-premises"),
	}
	if len(p.OnPrem) > 1 {
		out = append(out, c(op0, p.OnPrem[1], false, "Meeting inside on-premises (baseline)"))
	}
	if len(p.Cloud) > 1 {
		out = append(out, c(cl0, p.Cloud[1], false, "Meeting inside Exchange Online (baseline)"))
	}
	return out
}

func meetingSpecs(p *config.Plan) []Spec {
	cs := meetingCases(p)
	out := make([]Spec, len(cs))
	for i, c := range cs {
		out[i] = c.spec
	}
	return out
}

func runMeetings(ctx context.Context, r *Runner, specs []Spec) []Result {
	byID := map[string]meetingCase{}
	for _, c := range meetingCases(r.Plan) {
		byID[c.spec.ID] = c
	}
	mt := r.Plan.Meetings
	// Each test gets its own slot, so the meetings do not overlap.
	base := r.now().UTC().Truncate(time.Hour).Add(time.Hour + mt.Offset)
	slots := map[string]time.Time{}
	for i, sp := range specs {
		slots[sp.ID] = base.Add(time.Duration(i) * time.Hour)
	}
	return parallel(specs, func(sp Spec) Result {
		start := r.now()
		res := newResult(sp, start)
		runMeeting(ctx, r, res, byID[sp.ID], slots[sp.ID])
		return r.finish(res, start)
	})
}

func runMeeting(ctx context.Context, r *Runner, res *Result, c meetingCase, slotStart time.Time) {
	mt := r.Plan.Meetings
	slotEnd := slotStart.Add(mt.Duration)
	token, err := probe.NewToken()
	if err != nil {
		res.set(Fail, "%s", errText(err))
		return
	}
	subject := "hybridtest meeting " + token[:12]
	res.Evidence["subject"] = subject
	res.Evidence["slot_start"] = slotStart
	res.Evidence["slot_end"] = slotEnd

	orgCal, err := r.Backend.Calendar(ctx, c.organizer)
	if err != nil {
		res.set(Fail, "cannot open the organizer %s: %s", c.organizer.Address, errText(err))
		return
	}
	attCal, err := r.Backend.Calendar(ctx, c.attendee)
	if err != nil {
		res.set(Fail, "cannot open the attendee %s: %s", c.attendee.Address, errText(err))
		return
	}

	// 1. The organizer sends the invitation.
	res.step("%s sends %q to %s for %s – %s UTC", c.organizer.Address, subject, c.attendee.Address, slotStart.Format("2006-01-02 15:04"), slotEnd.Format("15:04"))
	sent := r.now()
	orgID, err := orgCal.CreateSeed(ctx, Seed{
		Subject:   subject,
		Body:      "Created by hybridtest to check meetings across Exchange on-premises and Exchange Online. It is cancelled when the test ends.",
		Start:     slotStart,
		End:       slotEnd,
		Attendees: []string{c.attendee.Address},
	})
	if err != nil {
		res.set(Fail, "could not send the invitation: %s", errText(err))
		return
	}
	var attItem *CalendarItem
	defer func() {
		// Clean up with a fresh context so an interrupted run still removes
		// the meeting: the attendee's copy first, then the organizer's
		// (which sends the cancellation).
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if attItem != nil {
			if err := attCal.DeleteSeed(cctx, attItem.ID); err != nil {
				r.log().Warn("could not delete the attendee's meeting", "mailbox", c.attendee.Address, "subject", subject, "error", err)
			}
		}
		if err := orgCal.DeleteSeed(cctx, orgID); err != nil {
			r.log().Warn("could not cancel the test meeting", "mailbox", c.organizer.Address, "subject", subject, "error", err)
		}
	}()

	// 2. Wait for it in the attendee's calendar.
	var lastErr string
	found := poll(ctx, r, mt.Timeout, mt.Poll, func() bool {
		items, err := attCal.FindItems(ctx, slotStart.Add(-time.Hour), slotEnd.Add(time.Hour))
		if err != nil {
			lastErr = errText(err)
			return false
		}
		for _, it := range items {
			if strings.EqualFold(it.Subject, subject) {
				attItem = &it
				return true
			}
		}
		return false
	})
	if !found {
		msg := fmt.Sprintf("the invitation did not appear in the calendar of %s within %s (if automatic calendar processing is off it may wait in the Inbox)", c.attendee.Address, mt.Timeout)
		if lastErr != "" {
			msg += "; last error: " + lastErr
		}
		res.set(Fail, "%s", msg)
		return
	}
	arrived := r.now().Sub(sent)
	res.Evidence["invitation_seconds"] = arrived.Round(time.Second).Seconds()
	res.Evidence["attendee_response_before"] = attItem.Response
	res.step("invitation in the calendar of %s after %s (response %s)", c.attendee.Address, arrived.Round(time.Second), attItem.Response)
	var notes []string
	status := Pass
	if !attItem.Start.Equal(slotStart) || !attItem.End.Equal(slotEnd) {
		status = Warn
		notes = append(notes, fmt.Sprintf("the attendee sees %s – %s UTC (time zone conversion?)", attItem.Start.UTC().Format("2006-01-02 15:04"), attItem.End.UTC().Format("15:04")))
	}

	// 3. The attendee accepts.
	if err := attCal.Respond(ctx, *attItem, "accept"); err != nil {
		res.set(Fail, "%s could not accept: %s", c.attendee.Address, errText(err))
		return
	}
	accepted := r.now()
	res.step("%s accepts", c.attendee.Address)

	// 4. Wait for the acceptance at the organizer.
	lastErr, lastSeen := "", ""
	tracked := poll(ctx, r, mt.Timeout, mt.Poll, func() bool {
		ats, err := orgCal.Attendees(ctx, orgID)
		if err != nil {
			lastErr = errText(err)
			return false
		}
		a, ok := pickAttendee(ats, c.attendee.Address)
		if !ok {
			lastSeen = "attendee not listed"
			return false
		}
		lastSeen = a.Response
		return a.Response == RespAccepted
	})
	if !tracked {
		msg := fmt.Sprintf("the acceptance did not reach %s within %s (attendee response there: %s)", c.organizer.Address, mt.Timeout, orDash(lastSeen))
		if lastErr != "" {
			msg += "; last error: " + lastErr
		}
		res.set(Fail, "%s", msg)
		return
	}
	back := r.now().Sub(accepted)
	res.Evidence["response_seconds"] = back.Round(time.Second).Seconds()
	res.step("%s sees the acceptance after %s", c.organizer.Address, back.Round(time.Second))

	msg := fmt.Sprintf("invitation arrived after %s, acceptance tracked after %s", arrived.Round(time.Second), back.Round(time.Second))
	if len(notes) > 0 {
		msg += "; " + strings.Join(notes, "; ")
	}
	res.set(status, "%s", msg)
}

// poll calls check until it returns true or timeout has passed; it reports
// whether check succeeded.
func poll(ctx context.Context, r *Runner, timeout, every time.Duration, check func() bool) bool {
	deadline := r.now().Add(timeout)
	for {
		if ctx.Err() != nil {
			return false
		}
		if check() {
			return true
		}
		if !r.now().Before(deadline) {
			return false
		}
		if err := r.sleep(ctx, every); err != nil {
			return false
		}
	}
}

// pickAttendee finds the attendee by address; with a single attendee that
// does not match (an on-premises organizer may record an X.500 address) it
// is taken as the one.
func pickAttendee(ats []AttendeeStatus, addr string) (AttendeeStatus, bool) {
	for _, a := range ats {
		if strings.EqualFold(a.Address, addr) {
			return a, true
		}
	}
	if len(ats) == 1 {
		return ats[0], true
	}
	return AttendeeStatus{}, false
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
