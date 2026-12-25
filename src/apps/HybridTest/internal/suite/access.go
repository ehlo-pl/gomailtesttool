package suite

import (
	"context"
	"strings"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/config"
)

// Access tests: access.<name> opens every configured mailbox with its
// credentials (EWS GetFolder on-premises, a Graph message listing in the
// cloud, a login for external mailboxes).
func accessSpecs(p *config.Plan) []Spec {
	var out []Spec
	add := func(list []*config.Mailbox, side string) {
		for _, mb := range list {
			out = append(out, Spec{ID: "access." + mb.Name, Suite: config.SuiteAccess,
				Name: "Log on to " + side + " mailbox " + mb.Address + " (" + mb.Protocol() + ")"})
		}
	}
	add(p.OnPrem, "on-premises")
	add(p.Cloud, "cloud")
	add(p.External, "external")
	return out
}

func runAccess(ctx context.Context, r *Runner, specs []Spec) []Result {
	all := map[string]*config.Mailbox{}
	for _, list := range [][]*config.Mailbox{r.Plan.OnPrem, r.Plan.Cloud, r.Plan.External} {
		for _, mb := range list {
			all[mb.Name] = mb
		}
	}
	return parallel(specs, func(sp Spec) Result {
		start := r.now()
		res := newResult(sp, start)
		mb := all[strings.TrimPrefix(sp.ID, "access.")]
		res.step("open %s as %s", mb.Protocol(), mb.Name)
		if err := r.Backend.Logon(ctx, mb); err != nil {
			res.set(Fail, "cannot open the mailbox: %s", errText(err))
		} else {
			res.set(Pass, "mailbox opened (%d ms)", r.now().Sub(start).Milliseconds())
		}
		return r.finish(res, start)
	})
}
