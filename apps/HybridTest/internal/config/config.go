// Package config holds the hybridtest configuration: global settings
// (HYB environment prefix, "hybridtest:" config file section) and the YAML
// model of endpoints, mailboxes, expectations and suites.
package config

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/ehlo-pl/gomailtesttool/internal/common/endpoint"
	"github.com/ehlo-pl/gomailtesttool/internal/common/validation"
)

// AppName is the binary name.
const AppName = "hybridtest"

// Flag / key names of the global settings.
const (
	KeyConfig   = "config"
	KeyOut      = "out"
	KeyVerbose  = "verbose"
	KeyLogLevel = "loglevel"
)

// Suite names.
const (
	SuiteDiscovery = "discovery"
	SuiteAccess    = "access"
	SuiteMailflow  = "mailflow"
	SuiteFreeBusy  = "freebusy"
	SuiteMeetings  = "meetings"
)

// AllSuites lists the suites in run order.
var AllSuites = []string{SuiteDiscovery, SuiteAccess, SuiteMailflow, SuiteFreeBusy, SuiteMeetings}

// Free/busy detail levels accepted in expect.freebusy_detail.
const (
	DetailAvailabilityOnly = "AvailabilityOnly"
	DetailLimitedDetails   = "LimitedDetails"
)

// Endpoint is one named connection; see package endpoint.
type Endpoint = endpoint.Endpoint

// Mailbox is a test mailbox: an endpoint plus its SMTP address.
type Mailbox struct {
	Name     string // endpoint name
	Address  string
	Endpoint *Endpoint
}

// Protocol returns the endpoint protocol.
func (m *Mailbox) Protocol() string { return m.Endpoint.Protocol }

// Expect holds the pass criteria that depend on the hybrid configuration.
type Expect struct {
	// FreeBusyDetail is the detail level cross-premises queries must see
	// (AvailabilityOnly or LimitedDetails); "" records it without judging.
	FreeBusyDetail string
	// AuthAs is the X-MS-Exchange-Organization-AuthAs value cross-premises
	// probes must carry ("Internal"); "" records it without judging.
	AuthAs string
	// Headers are extra headers cross-premises probes must carry; the value
	// is matched as a case-insensitive substring ("" = header present).
	Headers map[string]string
	// NotJunk fails a probe found in Junk E-mail instead of the Inbox.
	NotJunk bool
}

// Mailflow holds the mail flow suite settings.
type Mailflow struct {
	Timeout   time.Duration // a probe not found by then is lost
	WarnAfter time.Duration // slower is "warn"
	Poll      time.Duration // time between checks
	Delete    bool          // delete found probes
	// Inbound, when set, sends Internet -> organization probes over this
	// SMTP endpoint (for example an external submission account).
	InboundEndpoint string
	InboundFrom     string
}

// FreeBusy holds the free/busy suite settings.
type FreeBusy struct {
	// Offset places the seeded appointment this long after the next full
	// hour (default 26h, outside working hours of the current day).
	Offset   time.Duration
	Duration time.Duration // length of the seeded appointment (default 30m)
	// Attempts and Wait control how often a query is repeated before it
	// fails (cross-premises free/busy may need a moment).
	Attempts int
	Wait     time.Duration
}

// Meetings holds the meetings suite settings.
type Meetings struct {
	// Offset places the test meeting this long after the next full hour
	// (default 50h, a different day than the free/busy seed).
	Offset   time.Duration
	Duration time.Duration // default 30m
	// Timeout bounds each wait: for the invitation in the attendee's
	// calendar, then for the response at the organizer (default 15m).
	Timeout time.Duration
	Poll    time.Duration // default 30s, minimum 5s
}

// Discovery holds the discovery suite settings.
type Discovery struct {
	CloudHost string // anonymous Autodiscover v2 host for redirects
}

// Plan is the parsed test configuration.
type Plan struct {
	Endpoints map[string]*Endpoint
	OnPrem    []*Mailbox
	Cloud     []*Mailbox
	External  []*Mailbox
	Expect    Expect
	Mailflow  Mailflow
	FreeBusy  FreeBusy
	Meetings  Meetings
	Discovery Discovery
	Suites    []string
}

// EndpointNames returns the endpoint names sorted.
func (p *Plan) EndpointNames() []string {
	names := make([]string, 0, len(p.Endpoints))
	for n := range p.Endpoints {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// HasSuite reports whether the suite is enabled.
func (p *Plan) HasSuite(s string) bool {
	for _, x := range p.Suites {
		if x == s {
			return true
		}
	}
	return false
}

// Config is the resolved global configuration.
type Config struct {
	ConfigFile string
	OutDir     string // "" = hybridtest-<timestamp> in the working directory
	Verbose    bool
	LogLevel   string
}

// RegisterPersistentFlags adds the global flags.
func RegisterPersistentFlags(cmd *cobra.Command) {
	f := cmd.PersistentFlags()
	f.String(KeyConfig, "", "YAML config file with endpoints:, mailboxes: and expect: (env: HYBCONFIG)")
	f.Bool(KeyVerbose, false, "Verbose (debug) logging (env: HYBVERBOSE)")
	f.String(KeyLogLevel, "INFO", "Log level: DEBUG, INFO, WARN, ERROR (env: HYBLOGLEVEL)")
}

// BindEnvs binds the HYB-prefixed environment variables.
func BindEnvs(v *viper.Viper) {
	for key, env := range map[string]string{
		KeyConfig:   "HYBCONFIG",
		KeyOut:      "HYBOUT",
		KeyVerbose:  "HYBVERBOSE",
		KeyLogLevel: "HYBLOGLEVEL",
	} {
		_ = v.BindEnv(key, env)
	}
}

// FromViper resolves the global configuration.
func FromViper(v *viper.Viper) *Config {
	return &Config{
		ConfigFile: v.GetString(KeyConfig),
		OutDir:     v.GetString(KeyOut),
		Verbose:    v.GetBool(KeyVerbose),
		LogLevel:   v.GetString(KeyLogLevel),
	}
}

// LoadPlan reads and validates the test configuration from a YAML file.
func LoadPlan(path string) (*Plan, error) {
	if path == "" {
		return nil, errors.New("a config file is required (--config, env HYBCONFIG)")
	}
	fv := viper.New()
	fv.SetConfigFile(path)
	fv.SetConfigType("yaml")
	if err := fv.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("failed to read config file %q: %w", path, err)
	}
	return PlanFromMap(fv.AllSettings(), os.LookupEnv)
}

// PlanFromMap builds a plan from the parsed YAML document.
func PlanFromMap(doc map[string]any, lookupEnv func(string) (string, bool)) (*Plan, error) {
	doc = lower(doc)
	p := &Plan{Endpoints: map[string]*Endpoint{}}

	eps, ok := doc["endpoints"].(map[string]any)
	if !ok || len(eps) == 0 {
		return nil, errors.New("config: 'endpoints:' must define at least one endpoint")
	}
	for name, raw := range eps {
		settings, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("endpoint %q: must be a mapping", name)
		}
		ep, err := endpoint.Parse(name, settings, lookupEnv)
		if err != nil {
			return nil, err
		}
		switch ep.Protocol {
		case "ews", "msgraph", "imap", "pop3", "gmail", "smtp":
		default:
			return nil, fmt.Errorf("endpoint %q: unsupported protocol %q (ews, msgraph, imap, pop3, gmail, smtp)", name, ep.Protocol)
		}
		p.Endpoints[ep.Name] = ep
	}

	mbs, _ := doc["mailboxes"].(map[string]any)
	mbs = lower(mbs)
	var err error
	if p.OnPrem, err = p.mailboxList(mbs["onprem"], "onprem", "ews"); err != nil {
		return nil, err
	}
	if p.Cloud, err = p.mailboxList(mbs["cloud"], "cloud", "msgraph"); err != nil {
		return nil, err
	}
	if p.External, err = p.mailboxList(mbs["external"], "external", "imap", "pop3", "gmail", "msgraph", "ews"); err != nil {
		return nil, err
	}
	if len(p.OnPrem) == 0 || len(p.Cloud) == 0 {
		return nil, errors.New("config: 'mailboxes:' needs at least one 'onprem' (ews) and one 'cloud' (msgraph) mailbox")
	}

	if err := p.parseExpect(lower(asMap(doc["expect"]))); err != nil {
		return nil, err
	}
	if err := p.parseMailflow(lower(asMap(doc["mailflow"]))); err != nil {
		return nil, err
	}
	if err := p.parseFreeBusy(lower(asMap(doc["freebusy"]))); err != nil {
		return nil, err
	}
	if err := p.parseMeetings(lower(asMap(doc["meetings"]))); err != nil {
		return nil, err
	}
	disc := lower(asMap(doc["discovery"]))
	p.Discovery.CloudHost = str(disc["cloud_host"])
	if p.Discovery.CloudHost == "" {
		p.Discovery.CloudHost = "outlook.office365.com"
	}
	if err := validation.ValidateHostname(p.Discovery.CloudHost); err != nil {
		return nil, fmt.Errorf("discovery.cloud_host: %w", err)
	}

	suites, err := ParseSuites(strList(doc["suites"]))
	if err != nil {
		return nil, err
	}
	p.Suites = suites
	return p, nil
}

// ParseSuites validates suite names; empty or "all" selects every suite.
func ParseSuites(names []string) ([]string, error) {
	if len(names) == 0 {
		return append([]string(nil), AllSuites...), nil
	}
	want := map[string]bool{}
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "all" {
			return append([]string(nil), AllSuites...), nil
		}
		found := false
		for _, s := range AllSuites {
			if s == n {
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown suite %q (%s, all)", n, strings.Join(AllSuites, ", "))
		}
		want[n] = true
	}
	var out []string
	for _, s := range AllSuites {
		if want[s] {
			out = append(out, s)
		}
	}
	return out, nil
}

func (p *Plan) mailboxList(raw any, role string, protocols ...string) ([]*Mailbox, error) {
	var out []*Mailbox
	seen := map[string]bool{}
	for _, name := range strList(raw) {
		name = strings.ToLower(name)
		ep, ok := p.Endpoints[name]
		if !ok {
			return nil, fmt.Errorf("mailboxes.%s: endpoint %q is not defined", role, name)
		}
		if !contains(protocols, ep.Protocol) {
			return nil, fmt.Errorf("mailboxes.%s: endpoint %q uses %s; allowed: %s", role, name, ep.Protocol, strings.Join(protocols, ", "))
		}
		if seen[name] {
			return nil, fmt.Errorf("mailboxes.%s: endpoint %q listed twice", role, name)
		}
		seen[name] = true
		addr := AddressOf(ep)
		if err := validation.ValidateEmail(addr); err != nil {
			return nil, fmt.Errorf("mailboxes.%s: endpoint %q: set 'address' (or 'mailbox') to its SMTP address: %w", role, name, err)
		}
		out = append(out, &Mailbox{Name: name, Address: addr, Endpoint: ep})
	}
	return out, nil
}

// AddressOf returns the SMTP address of an endpoint's mailbox: the
// 'address' setting, else 'mailbox', else a UPN-style 'username'.
func AddressOf(ep *Endpoint) string {
	for _, k := range []string{"address", "mailbox"} {
		if v := strings.TrimSpace(ep.String(k)); v != "" {
			return v
		}
	}
	u := strings.TrimSpace(ep.String("username"))
	if strings.Contains(u, "@") && !strings.Contains(u, `\`) {
		return u
	}
	return ""
}

func (p *Plan) parseExpect(m map[string]any) error {
	p.Expect.FreeBusyDetail = str(m["freebusy_detail"])
	switch strings.ToLower(p.Expect.FreeBusyDetail) {
	case "":
	case strings.ToLower(DetailAvailabilityOnly):
		p.Expect.FreeBusyDetail = DetailAvailabilityOnly
	case strings.ToLower(DetailLimitedDetails):
		p.Expect.FreeBusyDetail = DetailLimitedDetails
	default:
		return fmt.Errorf("expect.freebusy_detail: %q is not AvailabilityOnly or LimitedDetails", p.Expect.FreeBusyDetail)
	}
	p.Expect.AuthAs = "Internal"
	if v, ok := m["auth_as"]; ok {
		p.Expect.AuthAs = str(v)
	}
	p.Expect.NotJunk = true
	if v, ok := m["not_junk"]; ok {
		b, ok := v.(bool)
		if !ok {
			return errors.New("expect.not_junk: must be true or false")
		}
		p.Expect.NotJunk = b
	}
	p.Expect.Headers = map[string]string{}
	for k, v := range asMap(m["headers"]) {
		p.Expect.Headers[k] = str(v)
	}
	return nil
}

func (p *Plan) parseMailflow(m map[string]any) error {
	var err error
	mf := &p.Mailflow
	if mf.Timeout, err = duration(m, "timeout", 15*time.Minute); err != nil {
		return err
	}
	if mf.WarnAfter, err = duration(m, "warn_after", 5*time.Minute); err != nil {
		return err
	}
	if mf.Poll, err = duration(m, "poll", 30*time.Second); err != nil {
		return err
	}
	if mf.Poll < 5*time.Second {
		return errors.New("mailflow.poll: minimum is 5s")
	}
	if mf.WarnAfter > mf.Timeout {
		return errors.New("mailflow.warn_after must not exceed mailflow.timeout")
	}
	mf.Delete = true
	if v, ok := m["delete"]; ok {
		b, ok := v.(bool)
		if !ok {
			return errors.New("mailflow.delete: must be true or false")
		}
		mf.Delete = b
	}
	in := lower(asMap(m["inbound"]))
	if len(in) > 0 {
		mf.InboundEndpoint = strings.ToLower(str(in["endpoint"]))
		mf.InboundFrom = str(in["from"])
		ep, ok := p.Endpoints[mf.InboundEndpoint]
		if !ok {
			return fmt.Errorf("mailflow.inbound.endpoint %q is not defined", mf.InboundEndpoint)
		}
		if ep.Protocol != "smtp" {
			return fmt.Errorf("mailflow.inbound.endpoint %q must use smtp, not %s", mf.InboundEndpoint, ep.Protocol)
		}
		if err := validation.ValidateEmail(mf.InboundFrom); err != nil {
			return fmt.Errorf("mailflow.inbound.from: %w", err)
		}
	}
	return nil
}

func (p *Plan) parseFreeBusy(m map[string]any) error {
	var err error
	fb := &p.FreeBusy
	if fb.Offset, err = duration(m, "offset", 26*time.Hour); err != nil {
		return err
	}
	if fb.Duration, err = duration(m, "duration", 30*time.Minute); err != nil {
		return err
	}
	if fb.Duration < 5*time.Minute {
		return errors.New("freebusy.duration: minimum is 5m")
	}
	if fb.Wait, err = duration(m, "wait", 20*time.Second); err != nil {
		return err
	}
	fb.Attempts = 3
	if v, ok := m["attempts"]; ok {
		n, ok := v.(int)
		if !ok || n < 1 || n > 20 {
			return errors.New("freebusy.attempts: a number from 1 to 20")
		}
		fb.Attempts = n
	}
	return nil
}

func (p *Plan) parseMeetings(m map[string]any) error {
	var err error
	mt := &p.Meetings
	if mt.Offset, err = duration(m, "offset", 50*time.Hour); err != nil {
		return fmt.Errorf("meetings.%w", err)
	}
	if mt.Duration, err = duration(m, "duration", 30*time.Minute); err != nil {
		return fmt.Errorf("meetings.%w", err)
	}
	if mt.Duration < 5*time.Minute {
		return errors.New("meetings.duration: minimum is 5m")
	}
	if mt.Timeout, err = duration(m, "timeout", 15*time.Minute); err != nil {
		return fmt.Errorf("meetings.%w", err)
	}
	if mt.Poll, err = duration(m, "poll", 30*time.Second); err != nil {
		return fmt.Errorf("meetings.%w", err)
	}
	if mt.Poll < 5*time.Second {
		return errors.New("meetings.poll: minimum is 5s")
	}
	return nil
}

func duration(m map[string]any, key string, def time.Duration) (time.Duration, error) {
	s := str(m[key])
	if s == "" {
		return def, nil
	}
	d, err := endpoint.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s: must be positive", key)
	}
	return d, nil
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func lower(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[strings.ToLower(k)] = v
	}
	return out
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func strList(v any) []string {
	switch t := v.(type) {
	case nil:
		return nil
	case string:
		var out []string
		for _, p := range strings.Split(t, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s := str(x); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return t
	}
	return []string{str(v)}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
