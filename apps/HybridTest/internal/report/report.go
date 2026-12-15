// Package report renders hybridtest results: console text, JSON, JUnit XML
// (for CI pipelines) and a self-contained HTML page.
package report

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/suite"
)

// Run is one finished test run.
type Run struct {
	Tool     string         `json:"tool"`
	Version  string         `json:"version"`
	Host     string         `json:"host"`
	Config   string         `json:"config"`
	Started  time.Time      `json:"started"`
	Finished time.Time      `json:"finished"`
	Overall  suite.Status   `json:"overall"`
	Counts   map[string]int `json:"counts"`
	Results  []suite.Result `json:"results"`
}

// NewRun summarizes results.
func NewRun(version, host, configFile string, started, finished time.Time, results []suite.Result) *Run {
	counts := map[string]int{}
	for st, n := range suite.Counts(results) {
		counts[string(st)] = n
	}
	return &Run{
		Tool: "hybridtest", Version: version, Host: host, Config: configFile,
		Started: started, Finished: finished,
		Overall: suite.Overall(results), Counts: counts, Results: results,
	}
}

// ExitCode maps the overall status: 0 pass, 1 warn, 2 fail.
func (r *Run) ExitCode() int {
	switch r.Overall {
	case suite.Fail:
		return 2
	case suite.Warn:
		return 1
	}
	return 0
}

var marks = map[suite.Status]string{suite.Pass: "PASS", suite.Warn: "WARN", suite.Fail: "FAIL", suite.Skip: "SKIP"}

// Line is the one-line console form of a result.
func Line(r suite.Result) string {
	return fmt.Sprintf("%-4s  %-34s %6.1fs  %s", marks[r.Status], r.ID, r.Seconds(), r.Message)
}

// WriteText writes a console summary grouped by suite.
func WriteText(w io.Writer, run *Run) error {
	var b strings.Builder
	suiteName := ""
	for _, r := range run.Results {
		if r.Suite != suiteName {
			suiteName = r.Suite
			fmt.Fprintf(&b, "\n%s\n", strings.ToUpper(suiteName))
		}
		fmt.Fprintln(&b, Line(r))
	}
	fmt.Fprintf(&b, "\nOverall: %s  (pass %d, warn %d, fail %d, skip %d) in %s\n",
		marks[run.Overall], run.Counts["pass"], run.Counts["warn"], run.Counts["fail"], run.Counts["skip"],
		run.Finished.Sub(run.Started).Round(time.Second))
	_, err := io.WriteString(w, b.String())
	return err
}

// WriteJSON writes the run as indented JSON.
func WriteJSON(w io.Writer, run *Run) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(run)
}

// JUnit model.
type junitSuites struct {
	XMLName  xml.Name     `xml:"testsuites"`
	Name     string       `xml:"name,attr"`
	Tests    int          `xml:"tests,attr"`
	Failures int          `xml:"failures,attr"`
	Skipped  int          `xml:"skipped,attr"`
	Time     string       `xml:"time,attr"`
	Suites   []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name      string      `xml:"name,attr"`
	Tests     int         `xml:"tests,attr"`
	Failures  int         `xml:"failures,attr"`
	Skipped   int         `xml:"skipped,attr"`
	Time      string      `xml:"time,attr"`
	Timestamp string      `xml:"timestamp,attr"`
	Cases     []junitCase `xml:"testcase"`
}

type junitCase struct {
	Name      string        `xml:"name,attr"`
	Classname string        `xml:"classname,attr"`
	Time      string        `xml:"time,attr"`
	Failure   *junitMessage `xml:"failure,omitempty"`
	Skipped   *junitMessage `xml:"skipped,omitempty"`
	SystemOut string        `xml:"system-out,omitempty"`
}

type junitMessage struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr,omitempty"`
	Body    string `xml:",chardata"`
}

func secs(d time.Duration) string { return fmt.Sprintf("%.3f", d.Seconds()) }

// WriteJUnit writes JUnit XML. Failed tests are failures; warnings pass but
// carry "WARN:" in system-out so the pipeline stays green on degradation
// unless the exit code is used.
func WriteJUnit(w io.Writer, run *Run) error {
	bySuite := map[string]*junitSuite{}
	var order []string
	for _, r := range run.Results {
		s, ok := bySuite[r.Suite]
		if !ok {
			s = &junitSuite{Name: "hybridtest." + r.Suite, Timestamp: r.Started.UTC().Format(time.RFC3339)}
			bySuite[r.Suite] = s
			order = append(order, r.Suite)
		}
		c := junitCase{Name: r.ID, Classname: "hybridtest." + r.Suite, Time: secs(r.Duration)}
		out := r.Name + "\n" + strings.Join(r.Steps, "\n")
		switch r.Status {
		case suite.Fail:
			c.Failure = &junitMessage{Message: r.Message, Type: "fail", Body: out}
			s.Failures++
		case suite.Skip:
			c.Skipped = &junitMessage{Message: r.Message}
			s.Skipped++
		case suite.Warn:
			out = "WARN: " + r.Message + "\n" + out
		}
		c.SystemOut = out
		s.Tests++
		s.Cases = append(s.Cases, c)
	}
	root := junitSuites{Name: "hybridtest", Time: secs(run.Finished.Sub(run.Started))}
	for _, name := range order {
		s := bySuite[name]
		var total time.Duration
		for _, r := range run.Results {
			if r.Suite == name {
				total += r.Duration
			}
		}
		s.Time = secs(total)
		root.Tests += s.Tests
		root.Failures += s.Failures
		root.Skipped += s.Skipped
		root.Suites = append(root.Suites, *s)
	}
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(root); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}

// WriteHTML writes a self-contained HTML report.
func WriteHTML(w io.Writer, run *Run) error {
	type row struct {
		suite.Result
		Mark     string
		Evidence []string
	}
	type group struct {
		Name string
		Rows []row
	}
	var groups []group
	for _, r := range run.Results {
		if len(groups) == 0 || groups[len(groups)-1].Name != r.Suite {
			groups = append(groups, group{Name: r.Suite})
		}
		var ev []string
		keys := make([]string, 0, len(r.Evidence))
		for k := range r.Evidence {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b, _ := json.Marshal(r.Evidence[k])
			ev = append(ev, k+": "+string(b))
		}
		g := &groups[len(groups)-1]
		g.Rows = append(g.Rows, row{Result: r, Mark: marks[r.Status], Evidence: ev})
	}
	return htmlTmpl.Execute(w, map[string]any{
		"Run": run, "Groups": groups, "Mark": marks[run.Overall],
		"Duration": run.Finished.Sub(run.Started).Round(time.Second).String(),
	})
}

// WriteAll writes results.json, junit.xml and report.html into dir and
// returns their paths.
func WriteAll(dir string, run *Run) ([]string, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	files := []struct {
		name  string
		write func(io.Writer, *Run) error
	}{
		{"results.json", WriteJSON},
		{"junit.xml", WriteJUnit},
		{"report.html", WriteHTML},
	}
	var paths []string
	for _, f := range files {
		p := filepath.Join(dir, f.name)
		fh, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return paths, err
		}
		werr := f.write(fh, run)
		cerr := fh.Close()
		if werr != nil {
			return paths, fmt.Errorf("%s: %w", f.name, werr)
		}
		if cerr != nil {
			return paths, cerr
		}
		paths = append(paths, p)
	}
	return paths, nil
}

var htmlTmpl = template.Must(template.New("report").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>hybridtest {{.Mark}} – {{.Run.Started.Format "2006-01-02 15:04"}}</title>
<style>
:root { color-scheme: light dark; --pass:#1a7f37; --warn:#9a6700; --fail:#cf222e; --skip:#6e7781; --line:#d0d7de; }
body { font: 14px/1.45 system-ui, -apple-system, "Segoe UI", sans-serif; margin: 2rem auto; max-width: 1100px; padding: 0 1rem; }
h1 { font-size: 1.4rem; margin-bottom: .2rem; }
.meta { color: var(--skip); margin-bottom: 1.2rem; }
.badge { display: inline-block; padding: .1rem .5rem; border-radius: 4px; color: #fff; font-weight: 600; font-size: .8rem; }
.pass { background: var(--pass); } .warn { background: var(--warn); } .fail { background: var(--fail); } .skip { background: var(--skip); }
.counts span { margin-right: 1rem; }
h2 { font-size: 1.1rem; text-transform: capitalize; border-bottom: 1px solid var(--line); padding-bottom: .2rem; margin-top: 1.8rem; }
details { border: 1px solid var(--line); border-radius: 6px; margin: .4rem 0; padding: .4rem .6rem; }
summary { cursor: pointer; }
summary .id { font-family: ui-monospace, monospace; font-size: .85rem; margin: 0 .5rem; }
.msg { margin: .3rem 0 0 0; }
.name { color: var(--skip); }
ol, ul { margin: .3rem 0; padding-left: 1.4rem; font-size: .85rem; }
.ev { font-family: ui-monospace, monospace; font-size: .8rem; word-break: break-all; }
</style>
</head>
<body>
<h1>Exchange hybrid test <span class="badge {{.Run.Overall}}">{{.Mark}}</span></h1>
<div class="meta">{{.Run.Started.Format "2006-01-02 15:04:05 MST"}} · {{.Duration}} · host {{.Run.Host}} · {{.Run.Tool}} {{.Run.Version}}</div>
<div class="counts"><span>pass {{index .Run.Counts "pass"}}</span><span>warn {{index .Run.Counts "warn"}}</span><span>fail {{index .Run.Counts "fail"}}</span><span>skip {{index .Run.Counts "skip"}}</span></div>
{{range .Groups}}
<h2>{{.Name}}</h2>
{{range .Rows}}
<details{{if ne .Mark "PASS"}} open{{end}}>
<summary><span class="badge {{.Status}}">{{.Mark}}</span><span class="id">{{.ID}}</span>{{.Message}}</summary>
<div class="msg name">{{.Name}}{{if .Cross}} · crosses premises{{end}} · {{printf "%.1f" .Seconds}} s</div>
{{if .Steps}}<ol>{{range .Steps}}<li>{{.}}</li>{{end}}</ol>{{end}}
{{if .Evidence}}<ul class="ev">{{range .Evidence}}<li>{{.}}</li>{{end}}</ul>{{end}}
</details>
{{end}}
{{end}}
</body>
</html>
`))
