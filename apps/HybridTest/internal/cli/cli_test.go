package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testConfig = `
endpoints:
  op1:
    protocol: ews
    host: mail.contoso.com
    username: CONTOSO\hyb-op1
    password: ${HYB_TEST_PW}
    authmethod: NTLM
    address: hyb-op1@contoso.com
  cl1:
    protocol: msgraph
    tenantid: 00000000-0000-0000-0000-000000000000
    clientid: 00000000-0000-0000-0000-000000000000
    secret: ${HYB_TEST_PW}
    mailbox: hyb-cl1@contoso.com
mailboxes:
  onprem: [op1]
  cloud: [cl1]
`

func runCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "h.yaml")
	if err := os.WriteFile(path, []byte(testConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HYB_TEST_PW", "secret-value")
	root := NewRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append(args, "--config", path))
	err := root.Execute()
	return out.String(), err
}

func TestList(t *testing.T) {
	out, err := runCmd(t, "list", "--test", "freebusy*")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"freebusy.cl1-sees-op1", "freebusy.op1-sees-cl1"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "mailflow.") {
		t.Errorf("selector not applied:\n%s", out)
	}
}

func TestListSuiteFlag(t *testing.T) {
	out, err := runCmd(t, "list", "--suite", "access")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, "\n") != 2 || !strings.Contains(out, "access.op1") {
		t.Errorf("unexpected list:\n%s", out)
	}
}

func TestValidateMasksSecrets(t *testing.T) {
	out, err := runCmd(t, "validate")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "secret-value") {
		t.Errorf("secret printed:\n%s", out)
	}
	if !strings.Contains(out, "hyb-op1@contoso.com") || !strings.Contains(out, "(10 tests)") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

func TestBadSuite(t *testing.T) {
	if _, err := runCmd(t, "list", "--suite", "meetingz"); err == nil {
		t.Fatal("expected an error for an unknown suite")
	}
}
