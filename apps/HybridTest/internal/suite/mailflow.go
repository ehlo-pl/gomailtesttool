package suite

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/config"
	"github.com/ehlo-pl/gomailtesttool/internal/common/fetch"
	"github.com/ehlo-pl/gomailtesttool/internal/common/probe"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

// Route kinds of the mail flow suite.
const (
	kindCross    = "cross"    // on-premises <-> Exchange Online (the hybrid path)
	kindBaseline = "baseline" // inside one premises, to tell hybrid faults from local ones
	kindOutbound = "outbound" // organization -> Internet
	kindInbound  = "inbound"  // Internet -> organization
)

type route struct {
	spec   Spec
	kind   string
	sendEP *config.Endpoint
	from   string
	to     *config.Mailbox
}

// mailflowRoutes derives the routes from the plan:
//
//	every on-premises mailbox -> the first cloud mailbox (cross)
//	every cloud mailbox -> the first on-premises mailbox (cross)
//	first -> second mailbox inside each premises, when there are two (baseline)
//	first on-premises and first cloud mailbox -> every external mailbox (outbound)
//	inbound SMTP endpoint -> first on-premises and first cloud mailbox (inbound)
func mailflowRoutes(p *config.Plan) []route {
	var out []route
	add := func(kind string, ep *config.Endpoint, fromName, fromAddr string, to *config.Mailbox, name string) {
		id := "mailflow." + fromName + "-to-" + to.Name
		out = append(out, route{
			spec:   Spec{ID: id, Suite: config.SuiteMailflow, Name: name, Cross: kind == kindCross},
			kind:   kind,
			sendEP: ep, from: fromAddr, to: to,
		})
	}
	op0, cl0 := p.OnPrem[0], p.Cloud[0]
	for _, op := range p.OnPrem {
		add(kindCross, op.Endpoint, op.Name, op.Address, cl0, "Mail on-premises → Exchange Online: "+op.Address+" → "+cl0.Address)
	}
	for _, cl := range p.Cloud {
		add(kindCross, cl.Endpoint, cl.Name, cl.Address, op0, "Mail Exchange Online → on-premises: "+cl.Address+" → "+op0.Address)
	}
	if len(p.OnPrem) > 1 {
		add(kindBaseline, op0.Endpoint, op0.Name, op0.Address, p.OnPrem[1], "Mail inside on-premises (baseline): "+op0.Address+" → "+p.OnPrem[1].Address)
	}
	if len(p.Cloud) > 1 {
		add(kindBaseline, cl0.Endpoint, cl0.Name, cl0.Address, p.Cloud[1], "Mail inside Exchange Online (baseline): "+cl0.Address+" → "+p.Cloud[1].Address)
	}
	for _, ext := range p.External {
		add(kindOutbound, op0.Endpoint, op0.Name, op0.Address, ext, "Mail on-premises → Internet: "+op0.Address+" → "+ext.Address)
		add(kindOutbound, cl0.Endpoint, cl0.Name, cl0.Address, ext, "Mail Exchange Online → Internet: "+cl0.Address+" → "+ext.Address)
	}
	if p.Mailflow.InboundEndpoint != "" {
		ep := p.Endpoints[p.Mailflow.InboundEndpoint]
		for _, to := range []*config.Mailbox{op0, cl0} {
			add(kindInbound, ep, ep.Name, p.Mailflow.InboundFrom, to, "Mail Internet → organization: "+p.Mailflow.InboundFrom+" → "+to.Address)
		}
	}
	return out
}

func mailflowSpecs(p *config.Plan) []Spec {
	routes := mailflowRoutes(p)
	out := make([]Spec, len(routes))
	for i, rt := range routes {
		out[i] = rt.spec
	}
	return out
}

// pending is one sent probe waiting to be found.
type pending struct {
	rt      route
	res     *Result
	start   time.Time // test start
	token   string
	sentAt  time.Time
	found   bool
	foundAt time.Time
	folder  string
	raw     []byte
	match   probe.Found
	lastErr string // last error checking the target mailbox
}

// orgProtocol reports whether a mailbox has a Junk E-mail folder we can
// look into.
func orgProtocol(mb *config.Mailbox) bool {
	return mb.Protocol() == "ews" || mb.Protocol() == "msgraph"
}

func runMailflow(ctx context.Context, r *Runner, specs []Spec) []Result {
	want := map[string]bool{}
	for _, s := range specs {
		want[s.ID] = true
	}
	var items []*pending
	for _, rt := range mailflowRoutes(r.Plan) {
		if want[rt.spec.ID] {
			start := r.now()
			items = append(items, &pending{rt: rt, res: newResult(rt.spec, start), start: start})
		}
	}

	// 1. Send every probe.
	var firstSent time.Time
	for _, it := range items {
		if err := sendProbe(ctx, r, it); err != nil {
			it.res.set(Fail, "probe could not be sent: %s", errText(err))
			continue
		}
		if firstSent.IsZero() {
			firstSent = it.sentAt
		}
	}

	// 2. Poll the target mailboxes until every probe is found or the timeout
	// has passed.
	deadline := r.now().Add(r.Plan.Mailflow.Timeout)
	seen := map[string]map[string]bool{} // target mailbox -> examined keys
	for {
		open := waiting(items)
		if len(open) == 0 || ctx.Err() != nil {
			break
		}
		checkRound(ctx, r, open, firstSent, seen)
		if len(waiting(items)) == 0 || !r.now().Before(deadline) {
			break
		}
		if err := r.sleep(ctx, r.Plan.Mailflow.Poll); err != nil {
			break
		}
	}

	// 3. Judge.
	out := make([]Result, 0, len(items))
	for _, it := range items {
		if it.res.Status == "" {
			judgeProbe(r, it)
		}
		out = append(out, r.finish(it.res, it.start))
	}
	return out
}

func waiting(items []*pending) []*pending {
	var out []*pending
	for _, it := range items {
		if it.res.Status == "" && !it.found {
			out = append(out, it)
		}
	}
	return out
}

func sendProbe(ctx context.Context, r *Runner, it *pending) error {
	token, err := probe.NewToken()
	if err != nil {
		return err
	}
	it.token = token
	flow := strings.TrimPrefix(it.rt.spec.ID, "mailflow.")
	sentAt := r.now()
	raw, msgID, err := probe.BuildAs("hybridtest", flow, token, it.rt.from, []string{it.rt.to.Address}, sentAt)
	if err != nil {
		return err
	}
	it.res.Evidence["token"] = token
	it.res.Evidence["message_id"] = msgID
	it.res.step("send probe %s over %s endpoint %s, from %s to %s", token[:8], it.rt.sendEP.Protocol, it.rt.sendEP.Name, it.rt.from, it.rt.to.Address)
	s, err := r.Backend.Sender(ctx, it.rt.sendEP)
	if err != nil {
		return fmt.Errorf("open sender %s: %w", it.rt.sendEP.Name, err)
	}
	defer func() { _ = s.Close() }()
	sr, err := s.Send(ctx, send.Message{From: it.rt.from, To: []string{it.rt.to.Address}, Raw: raw})
	if err != nil {
		return err
	}
	it.sentAt = sentAt
	it.res.Evidence["send_response"] = sr.ServerResponse
	if sr.RemoteHost != "" {
		it.res.Evidence["send_host"] = sr.RemoteHost
	}
	return nil
}

// checkRound opens every target mailbox that still has pending probes once
// and looks for them in the Inbox and, for Exchange mailboxes, Junk E-mail.
func checkRound(ctx context.Context, r *Runner, open []*pending, firstSent time.Time, seen map[string]map[string]bool) {
	byTarget := map[string][]*pending{}
	var targets []*config.Mailbox
	for _, it := range open {
		if _, ok := byTarget[it.rt.to.Name]; !ok {
			targets = append(targets, it.rt.to)
		}
		byTarget[it.rt.to.Name] = append(byTarget[it.rt.to.Name], it)
	}
	for _, mb := range targets {
		list := byTarget[mb.Name]
		tokens := map[string]*pending{}
		for _, it := range list {
			tokens[it.token] = it
		}
		if seen[mb.Name] == nil {
			seen[mb.Name] = map[string]bool{}
		}
		err := checkMailbox(ctx, r, mb, firstSent, tokens, seen[mb.Name])
		for _, it := range list {
			if err != nil && !it.found {
				it.lastErr = errText(err)
			}
		}
		if err != nil {
			r.log().Warn("mailbox check failed", "mailbox", mb.Name, "error", err)
		}
	}
}

func checkMailbox(ctx context.Context, r *Runner, mb *config.Mailbox, firstSent time.Time, tokens map[string]*pending, seen map[string]bool) error {
	sess, err := r.Backend.Fetcher(ctx, mb.Endpoint)
	if err != nil {
		return fmt.Errorf("open %s: %w", mb.Name, err)
	}
	defer func() { _ = sess.Close() }()
	folders := []string{""}
	if orgProtocol(mb) {
		folders = []string{"inbox", "junkemail"}
	}
	var errs []error
	for _, folder := range folders {
		remaining := 0
		for _, it := range tokens {
			if !it.found {
				remaining++
			}
		}
		if remaining == 0 {
			break
		}
		crit := fetch.Criteria{
			Folder:  folder,
			Since:   firstSent.Add(-10 * time.Minute),
			Subject: probe.SubjectMarker,
			SkipKey: func(k string) bool { return seen[folder+"|"+k] },
		}
		err := sess.Fetch(ctx, crit, func(_ context.Context, m fetch.RawMessage) error {
			seen[folder+"|"+m.Key] = true
			f, ok := probe.Match(m.Raw)
			if !ok {
				return nil
			}
			it, ok := tokens[f.Token]
			if !ok || it.found {
				return nil
			}
			it.found, it.foundAt, it.raw, it.match = true, r.now(), m.Raw, f
			it.folder = folder
			if it.folder == "" {
				it.folder = "inbox"
			}
			it.res.step("found in %s of %s after %s", it.folder, mb.Address, it.foundAt.Sub(it.sentAt).Round(time.Second))
			if r.Plan.Mailflow.Delete {
				if derr := sess.Delete(ctx, m.Key); derr != nil {
					it.res.step("could not delete the probe: %s", errText(derr))
				}
			}
			return nil
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("%s/%s: %w", mb.Name, folderLabel(folder), err))
		}
	}
	return errors.Join(errs...)
}

func folderLabel(f string) string {
	if f == "" {
		return "inbox"
	}
	return f
}

// judgeProbe sets the status of a probe that was sent.
func judgeProbe(r *Runner, it *pending) {
	exp := r.Plan.Expect
	if !it.found {
		msg := fmt.Sprintf("probe not delivered within %s", r.Plan.Mailflow.Timeout)
		if it.lastErr != "" {
			msg += "; the target mailbox could not be checked: " + it.lastErr
		}
		it.res.set(Fail, "%s", msg)
		return
	}
	latency := it.foundAt.Sub(it.sentAt)
	if a := it.match.Arrived; !a.IsZero() && a.After(it.sentAt.Add(-time.Minute)) && a.Before(it.foundAt.Add(time.Minute)) {
		latency = a.Sub(it.sentAt)
	}
	if latency < 0 {
		latency = 0
	}
	it.res.Evidence["latency_seconds"] = latency.Round(time.Second).Seconds()
	it.res.Evidence["hops"] = it.match.Hops
	it.res.Evidence["folder"] = it.folder
	if it.match.AuthResults != "" {
		it.res.Evidence["authentication_results"] = it.match.AuthResults
	}
	ex := probe.Exchange(it.raw)
	if ex.AuthAs != "" || ex.HasSCL {
		it.res.Evidence["exchange"] = ex
	}

	status, notes := Pass, []string{}
	if it.folder == "junkemail" {
		if exp.NotJunk {
			status = Fail
			notes = append(notes, "delivered to Junk E-mail")
		} else {
			notes = append(notes, "delivered to Junk E-mail (allowed)")
		}
	}
	if it.rt.kind == kindCross {
		if exp.AuthAs != "" {
			switch {
			case ex.AuthAs == "":
				status = Worst(status, Warn)
				notes = append(notes, "X-MS-Exchange-Organization-AuthAs not visible in the delivered copy")
			case !strings.EqualFold(ex.AuthAs, exp.AuthAs):
				status = Fail
				notes = append(notes, fmt.Sprintf("AuthAs is %s, expected %s: the message was not attributed as internal (hybrid connector / TLS certificate)", ex.AuthAs, exp.AuthAs))
			}
		}
		for name, want := range exp.Headers {
			vals := probe.Header(it.raw, name)
			switch {
			case len(vals) == 0:
				status = Fail
				notes = append(notes, "header "+name+" missing")
			case want != "" && !anyContains(vals, want):
				status = Fail
				notes = append(notes, fmt.Sprintf("header %s is %q, expected to contain %q", name, vals[0], want))
			}
		}
	}
	if latency > r.Plan.Mailflow.WarnAfter {
		status = Worst(status, Warn)
		notes = append(notes, fmt.Sprintf("slower than %s", r.Plan.Mailflow.WarnAfter))
	}
	msg := fmt.Sprintf("delivered in %s to %s", latency.Round(time.Second), it.folder)
	if ex.AuthAs != "" {
		msg += ", AuthAs " + ex.AuthAs
	}
	if len(notes) > 0 {
		msg += "; " + strings.Join(notes, "; ")
	}
	it.res.set(status, "%s", msg)
}

func anyContains(vals []string, want string) bool {
	for _, v := range vals {
		if strings.Contains(strings.ToLower(v), strings.ToLower(want)) {
			return true
		}
	}
	return false
}
