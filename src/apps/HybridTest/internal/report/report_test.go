package report

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/suite"
)

func sampleRun() *Run {
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	res := []suite.Result{
		{Spec: suite.Spec{ID: "access.op1", Suite: "access", Name: "Log on"}, Status: suite.Pass, Message: "mailbox opened", Started: t0, Duration: time.Second},
		{Spec: suite.Spec{ID: "mailflow.op1-to-cl1", Suite: "mailflow", Name: "Mail op→cl", Cross: true}, Status: suite.Fail,
			Message: "AuthAs is Anonymous <check connector>", Started: t0, Duration: 90 * time.Second,
			Steps: []string{"send probe", "found in inbox"}, Evidence: map[string]any{"latency_seconds": 61.0, "folder": "inbox"}},
		{Spec: suite.Spec{ID: "mailflow.cl1-to-op1", Suite: "mailflow"}, Status: suite.Warn, Message: "slow", Started: t0, Duration: time.Minute},
	}
	return NewRun("4.4.0", "jumphost", "h.yaml", t0, t0.Add(2*time.Minute), res)
}

func TestRunSummary(t *testing.T) {
	r := sampleRun()
	if r.Overall != suite.Fail || r.ExitCode() != 2 || r.Counts["pass"] != 1 || r.Counts["warn"] != 1 {
		t.Fatalf("run = %+v", r)
	}
	r.Results = r.Results[:1]
	if NewRun("", "", "", r.Started, r.Finished, r.Results).ExitCode() != 0 {
		t.Error("pass exit code")
	}
}

func TestWriteText(t *testing.T) {
	var b bytes.Buffer
	if err := WriteText(&b, sampleRun()); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"ACCESS", "MAILFLOW", "FAIL  mailflow.op1-to-cl1", "Overall: FAIL  (pass 1, warn 1, fail 1, skip 0) in 2m0s"} {
		if !strings.Contains(out, want) {
			t.Errorf("text lacks %q:\n%s", want, out)
		}
	}
}

func TestWriteJSON(t *testing.T) {
	var b bytes.Buffer
	if err := WriteJSON(&b, sampleRun()); err != nil {
		t.Fatal(err)
	}
	var back Run
	if err := json.Unmarshal(b.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
	if back.Overall != suite.Fail || len(back.Results) != 3 || back.Results[1].Evidence["folder"] != "inbox" {
		t.Errorf("round trip = %+v", back)
	}
}

func TestWriteJUnit(t *testing.T) {
	var b bytes.Buffer
	if err := WriteJUnit(&b, sampleRun()); err != nil {
		t.Fatal(err)
	}
	var js junitSuites
	if err := xml.Unmarshal(b.Bytes(), &js); err != nil {
		t.Fatalf("invalid XML: %v\n%s", err, b.String())
	}
	if js.Tests != 3 || js.Failures != 1 || len(js.Suites) != 2 || js.Suites[1].Name != "hybridtest.mailflow" {
		t.Errorf("junit = %+v", js)
	}
	fc := js.Suites[1].Cases[0]
	if fc.Failure == nil || !strings.Contains(fc.Failure.Message, "Anonymous") {
		t.Errorf("failure case = %+v", fc)
	}
	if !strings.HasPrefix(js.Suites[1].Cases[1].SystemOut, "WARN: slow") {
		t.Errorf("warn case = %+v", js.Suites[1].Cases[1])
	}
}

func TestWriteHTMLAndAll(t *testing.T) {
	var b bytes.Buffer
	if err := WriteHTML(&b, sampleRun()); err != nil {
		t.Fatal(err)
	}
	h := b.String()
	if !strings.Contains(h, "&lt;check connector&gt;") || strings.Contains(h, "<check connector>") {
		t.Error("message not escaped")
	}
	if !strings.Contains(h, `latency_seconds: 61`) || !strings.Contains(h, "crosses premises") {
		t.Error("evidence or cross marker missing")
	}
	dir := filepath.Join(t.TempDir(), "out")
	paths, err := WriteAll(dir, sampleRun())
	if err != nil || len(paths) != 3 {
		t.Fatalf("WriteAll = %v %v", paths, err)
	}
	for _, p := range paths {
		if st, err := os.Stat(p); err != nil || st.Size() == 0 {
			t.Errorf("%s: %v", p, err)
		}
	}
}
