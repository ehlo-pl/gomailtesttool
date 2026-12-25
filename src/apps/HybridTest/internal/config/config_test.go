package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sample = `
endpoints:
  op1: { protocol: ews, host: mail.contoso.com, username: 'CONTOSO\hyb-op1', password: '${HYB_TEST_PW}', mailbox: hyb-op1@contoso.com }
  op2: { protocol: ews, host: mail.contoso.com, username: hyb-op2@contoso.com, password: x }
  cl1: { protocol: msgraph, tenantid: 11111111-1111-1111-1111-111111111111, clientid: 22222222-2222-2222-2222-222222222222, secret: s, mailbox: hyb-cl1@contoso.com }
  ext: { protocol: imap, host: imap.example.net, imaps: true, username: probe, password: x, address: probe@example.net }
  sub: { protocol: smtp, host: smtp.example.net, port: 587, username: probe, password: x }
mailboxes:
  onprem: [op1, op2]
  cloud: cl1
  external: [ext]
expect:
  freebusy_detail: limiteddetails
  headers:
    X-MS-Exchange-Organization-AuthSource: contoso
mailflow:
  timeout: 10m
  warn_after: 2m
  inbound: { endpoint: sub, from: probe@example.net }
freebusy:
  attempts: 5
suites: [mailflow, discovery]
`

func load(t *testing.T, y string) (*Plan, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "h.yaml")
	if err := os.WriteFile(p, []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadPlan(p)
}

func TestLoadPlan(t *testing.T) {
	t.Setenv("HYB_TEST_PW", "pw")
	p, err := load(t, sample)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.OnPrem) != 2 || len(p.Cloud) != 1 || len(p.External) != 1 {
		t.Fatalf("mailboxes %d/%d/%d", len(p.OnPrem), len(p.Cloud), len(p.External))
	}
	if p.OnPrem[0].Address != "hyb-op1@contoso.com" || p.OnPrem[1].Address != "hyb-op2@contoso.com" || p.External[0].Address != "probe@example.net" {
		t.Errorf("addresses: %s %s %s", p.OnPrem[0].Address, p.OnPrem[1].Address, p.External[0].Address)
	}
	if p.Endpoints["op1"].String("password") != "pw" {
		t.Error("env not expanded")
	}
	if p.Expect.FreeBusyDetail != DetailLimitedDetails || p.Expect.AuthAs != "Internal" || !p.Expect.NotJunk {
		t.Errorf("expect = %+v", p.Expect)
	}
	if p.Expect.Headers["x-ms-exchange-organization-authsource"] != "contoso" {
		t.Errorf("headers = %v", p.Expect.Headers)
	}
	mf := p.Mailflow
	if mf.Timeout != 10*time.Minute || mf.WarnAfter != 2*time.Minute || mf.Poll != 30*time.Second || !mf.Delete || mf.InboundEndpoint != "sub" {
		t.Errorf("mailflow = %+v", mf)
	}
	if p.FreeBusy.Attempts != 5 || p.FreeBusy.Offset != 26*time.Hour || p.FreeBusy.Duration != 30*time.Minute {
		t.Errorf("freebusy = %+v", p.FreeBusy)
	}
	if strings.Join(p.Suites, ",") != "discovery,mailflow" {
		t.Errorf("suites = %v (want run order)", p.Suites)
	}
	if p.Discovery.CloudHost != "outlook.office365.com" {
		t.Errorf("cloud host = %s", p.Discovery.CloudHost)
	}
}

func TestLoadPlanErrors(t *testing.T) {
	t.Setenv("HYB_TEST_PW", "pw")
	cases := []struct{ name, from, to, want string }{
		{"no cloud", "  cloud: cl1\n", "", "at least one 'onprem'"},
		{"cloud over ews", "  cloud: cl1\n", "  cloud: op2\n", "allowed: msgraph"},
		{"unknown mailbox", "  cloud: cl1\n", "  cloud: nope\n", `"nope" is not defined`},
		{"no address", "username: hyb-op2@contoso.com", `username: 'CONTOSO\x'`, "set 'address'"},
		{"bad detail", "freebusy_detail: limiteddetails", "freebusy_detail: full", "freebusy_detail"},
		{"bad suite", "suites: [mailflow, discovery]", "suites: [mailflow, sharing]", "unknown suite"},
		{"warn after timeout", "warn_after: 2m", "warn_after: 20m", "warn_after must not exceed"},
		{"inbound not smtp", "endpoint: sub, from", "endpoint: ext, from", "must use smtp"},
		{"bad protocol", "protocol: imap, host: imap", "protocol: jmap, host: imap", "unsupported protocol"},
		{"missing env", "'${HYB_TEST_PW}'", "'${HYB_NOT_SET_XYZ}'", "HYB_NOT_SET_XYZ is not set"},
		{"bad attempts", "attempts: 5", "attempts: 0", "freebusy.attempts"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			y := strings.Replace(sample, tc.from, tc.to, 1)
			if y == sample {
				t.Fatalf("replacement %q not found", tc.from)
			}
			_, err := load(t, y)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestParseSuites(t *testing.T) {
	s, err := ParseSuites(nil)
	if err != nil || len(s) != len(AllSuites) {
		t.Fatalf("default = %v %v", s, err)
	}
	s, _ = ParseSuites([]string{"FreeBusy", "access"})
	if strings.Join(s, ",") != "access,freebusy" {
		t.Errorf("order = %v", s)
	}
	if s, _ := ParseSuites([]string{"all"}); len(s) != len(AllSuites) {
		t.Errorf("all = %v", s)
	}
}
