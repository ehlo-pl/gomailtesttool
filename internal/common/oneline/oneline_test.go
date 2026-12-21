package oneline

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

var columns = []string{"Action", "Status", "Server", "Subject", "Error"}

func summary(t *testing.T, err error, rows ...[]string) string {
	t.Helper()
	reset()
	t.Cleanup(reset)
	for _, r := range rows {
		Record(columns, r)
	}
	var out bytes.Buffer
	Print(&out, "smtp test", err)
	line, ok := strings.CutSuffix(out.String(), "\n")
	if !ok || strings.ContainsAny(line, "\r\n") {
		t.Fatalf("not exactly one line: %q", out.String())
	}
	return line[len("2006-01-02 15:04:05 "):]
}

func TestPrint(t *testing.T) {
	cases := []struct {
		name string
		err  error
		rows [][]string
		want string
	}{
		{"no rows", nil, nil, "smtp test SUCCESS"},
		{"one row", nil, [][]string{{"a", "SUCCESS", "h", "two words", ""}},
			`smtp test SUCCESS server=h subject="two words"`},
		{"failure uses the final error", errors.New("odd\nthing"), [][]string{{"a", "FAILURE", "h", "", "shorter"}},
			`smtp test FAILURE server=h error="odd thing"`},
		{"several rows show common columns", nil, [][]string{{"a", "SUCCESS", "h", "x", ""}, {"a", "SUCCESS", "h", "y", ""}, {"a", "SUCCESS", "h", "x", ""}},
			"smtp test SUCCESS records=3 server=h"},
		{"failed rows", nil, [][]string{{"a", "SUCCESS", "h", "x", ""}, {"a", "Error: no", "h", "y", ""}},
			"smtp test SUCCESS records=2 failed=1 server=h"},
		{"control characters", nil, [][]string{{"a", "SUCCESS", "h", "\x1b[2Jx", ""}},
			`smtp test SUCCESS server=h subject="\x1b[2Jx"`},
		{"long value", nil, [][]string{{"a", "SUCCESS", "h", strings.Repeat("é", 150), ""}},
			"smtp test SUCCESS server=h subject=" + strings.Repeat("é", maxValue) + "..."},
		{"short row", nil, [][]string{{"a", "SUCCESS"}}, "smtp test SUCCESS"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := summary(t, c.err, c.rows...); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

func TestCheckConflicts(t *testing.T) {
	cases := []struct {
		oneline, quiet, verbose bool
		level                   string
		wantErr                 bool
	}{
		{true, false, false, "INFO", false},
		{true, true, false, "INFO", true},
		{true, false, true, "INFO", true},
		{true, false, false, "debug", true},
		{false, true, true, "DEBUG", false},
	}
	for _, c := range cases {
		if err := CheckConflicts(c.oneline, c.quiet, c.verbose, c.level); (err != nil) != c.wantErr {
			t.Errorf("%+v: err = %v", c, err)
		}
	}
}
