package suite

import (
	"context"
	"strings"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/config"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/ews"
)

// Discovery tests:
//
//	discovery.onprem.<op>: on-premises Autodiscover answers for an on-premises
//	  mailbox with its EWS URL (credentials of that mailbox).
//	discovery.cloud.<cl>: on-premises Autodiscover answers for a mailbox in
//	  Exchange Online with RedirectAddress (its targetAddress), and the
//	  redirect resolves with Exchange Online Autodiscover.
func discoverySpecs(p *config.Plan) []Spec {
	var out []Spec
	for _, mb := range p.OnPrem {
		out = append(out, Spec{ID: "discovery.onprem." + mb.Name, Suite: config.SuiteDiscovery,
			Name: "Autodiscover of on-premises mailbox " + mb.Address})
	}
	for _, mb := range p.Cloud {
		out = append(out, Spec{ID: "discovery.cloud." + mb.Name, Suite: config.SuiteDiscovery, Cross: true,
			Name: "Autodiscover of cloud mailbox " + mb.Address + " through on-premises (redirect)"})
	}
	return out
}

func runDiscovery(ctx context.Context, r *Runner, specs []Spec) []Result {
	byName := func(list []*config.Mailbox, name string) *config.Mailbox {
		for _, m := range list {
			if m.Name == name {
				return m
			}
		}
		return nil
	}
	return parallel(specs, func(sp Spec) Result {
		start := r.now()
		res := newResult(sp, start)
		switch {
		case strings.HasPrefix(sp.ID, "discovery.onprem."):
			mb := byName(r.Plan.OnPrem, strings.TrimPrefix(sp.ID, "discovery.onprem."))
			discoverOnPrem(ctx, r, res, mb)
		case strings.HasPrefix(sp.ID, "discovery.cloud."):
			mb := byName(r.Plan.Cloud, strings.TrimPrefix(sp.ID, "discovery.cloud."))
			discoverCloud(ctx, r, res, r.Plan.OnPrem[0], mb)
		}
		return r.finish(res, start)
	})
}

func discoverOnPrem(ctx context.Context, r *Runner, res *Result, mb *config.Mailbox) {
	res.step("GetUserSettings for %s at the on-premises Autodiscover endpoint, as %s", mb.Address, mb.Name)
	ad, err := r.Backend.Autodiscover(ctx, mb, mb.Address)
	if ad != nil {
		res.Evidence["autodiscover"] = ad
	}
	if err != nil {
		res.set(Fail, "Autodiscover failed: %s", errText(err))
		return
	}
	switch {
	case ad.Redirected():
		res.set(Fail, "on-premises mailbox was redirected (%s %s): is it migrated to Exchange Online?", ad.ErrorCode, ad.RedirectTarget)
	case !ad.OK():
		res.set(Fail, "Autodiscover error %s: %s", ad.ErrorCode, ad.ErrorMessage)
	case ad.EWSURL() == "":
		res.set(Fail, "Autodiscover returned no EWS URL")
	default:
		res.set(Pass, "EWS URL %s (%d ms)", ad.EWSURL(), ad.Elapsed.Milliseconds())
	}
}

func discoverCloud(ctx context.Context, r *Runner, res *Result, as, mb *config.Mailbox) {
	res.step("GetUserSettings for %s at the on-premises Autodiscover endpoint, as %s", mb.Address, as.Name)
	ad, err := r.Backend.Autodiscover(ctx, as, mb.Address)
	if ad != nil {
		res.Evidence["autodiscover"] = ad
	}
	if err != nil {
		res.set(Fail, "on-premises Autodiscover failed: %s", errText(err))
		return
	}
	target := ""
	switch {
	case ad.ErrorCode == ews.AutodiscoverRedirectAddress && ad.RedirectTarget != "":
		target = ad.RedirectTarget
		res.step("redirected to %s", target)
		if !strings.HasSuffix(strings.ToLower(target), ".mail.onmicrosoft.com") {
			res.step("note: the target is not a *.mail.onmicrosoft.com routing address")
		}
	case ad.ErrorCode == ews.AutodiscoverRedirectURL:
		res.set(Warn, "redirected to a URL (%s), not to an address; Outlook can follow it, but it is not the usual hybrid answer", ad.RedirectTarget)
		return
	case ad.OK():
		res.set(Fail, "on-premises Autodiscover answered with settings (EWS %s) instead of a redirect: the mailbox is not a remote (cloud) mailbox on-premises", ad.EWSURL())
		return
	default:
		res.set(Fail, "on-premises Autodiscover error %s: %s (the remote mailbox / targetAddress may be missing)", ad.ErrorCode, ad.ErrorMessage)
		return
	}
	res.step("anonymous Autodiscover v2 for %s at %s", target, r.Plan.Discovery.CloudHost)
	v2, err := r.Backend.CloudAutodiscover(ctx, as, r.Plan.Discovery.CloudHost, target)
	if v2 != nil {
		res.Evidence["cloud_autodiscover"] = v2
	}
	if err != nil {
		res.set(Fail, "redirect target %s does not resolve in Exchange Online: %s", target, errText(err))
		return
	}
	res.set(Pass, "redirected to %s, Exchange Online EWS URL %s", target, v2.URL)
}
