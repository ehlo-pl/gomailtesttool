// Package oneline implements the --oneline mode shared by all protocol
// actions: the process prints exactly one line that summarises the action,
// built from the rows the action writes to its result log.
//
// It builds on quiet mode, which silences everything else. The result log
// itself is written as usual.
package oneline

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ehlo-pl/gomailtesttool/internal/common/errclass"
	"github.com/ehlo-pl/gomailtesttool/internal/common/quiet"
)

// maxValue limits the length of a result column, in characters. Capability
// and certificate name lists can be very long. Errors are never cut.
const maxValue = 100

type field struct {
	column, value string
	varies        bool // rows disagree on the value
}

var (
	mu      sync.Mutex
	enabled bool
	fields  []field
	rows    int
	failed  int
)

// Enable switches the process into one-line mode. Like quiet mode it is never
// undone.
func Enable() {
	quiet.Enable()
	quiet.SuppressData()
	mu.Lock()
	defer mu.Unlock()
	enabled = true
}

// Enabled reports whether one-line mode is active.
func Enabled() bool {
	mu.Lock()
	defer mu.Unlock()
	return enabled
}

// CheckConflicts returns an error when one-line mode is combined with an
// option that asks for less or more output.
func CheckConflicts(oneline, quiet, verbose bool, logLevel string) error {
	switch {
	case !oneline:
		return nil
	case quiet:
		return fmt.Errorf("--oneline cannot be combined with --quiet")
	case verbose:
		return fmt.Errorf("--oneline cannot be combined with --verbose")
	case strings.EqualFold(strings.TrimSpace(logLevel), "debug"):
		return fmt.Errorf("--oneline cannot be combined with --loglevel debug")
	}
	return nil
}

// Record adds one result log row to the summary.
func Record(columns, row []string) {
	mu.Lock()
	defer mu.Unlock()
	rows++
	for i := 0; i < len(columns) && i < len(row); i++ {
		if columns[i] == "Status" && isFailure(row[i]) {
			failed++
		}
		if j := indexOf(columns[i]); j < 0 {
			fields = append(fields, field{column: columns[i], value: row[i]})
		} else if fields[j].value != row[i] {
			fields[j].varies = true
		}
	}
}

// Print writes the summary line of command, which ended with err:
//
//	<time> <command> SUCCESS|FAILURE [records=N] [failed=N] [column=value ...] [error=...]
//
// With several rows only the columns on which all rows agree are shown.
func Print(w io.Writer, command string, err error) {
	mu.Lock()
	defer mu.Unlock()

	status := "SUCCESS"
	if err != nil {
		status = "FAILURE"
		var special interface{ OnelineStatus() string }
		if errors.As(err, &special) {
			status = special.OnelineStatus()
		}
	}
	parts := []string{time.Now().Format("2006-01-02 15:04:05"), command, status}
	if rows > 1 {
		parts = append(parts, fmt.Sprintf("records=%d", rows))
	}
	if failed > 0 && (err == nil || failed < rows) {
		parts = append(parts, fmt.Sprintf("failed=%d", failed))
	}
	for _, f := range fields {
		if f.varies || strings.TrimSpace(f.value) == "" {
			continue
		}
		switch f.column {
		case "Action", "Status":
			continue
		case "Error":
			if err != nil {
				continue // err itself is more complete
			}
		}
		parts = append(parts, strings.ToLower(f.column)+"="+format(shorten(f.value)))
	}
	if err != nil {
		parts = append(parts, "error="+format(errclass.Describe(err)))
	}
	_, _ = fmt.Fprintln(w, strings.Join(parts, " "))
}

func isFailure(status string) bool {
	return strings.HasPrefix(status, "FAIL") || strings.HasPrefix(status, "Error")
}

func indexOf(column string) int {
	for i, f := range fields {
		if f.column == column {
			return i
		}
	}
	return -1
}

func shorten(s string) string {
	if utf8.RuneCountInString(s) <= maxValue {
		return s
	}
	return string([]rune(s)[:maxValue]) + "..."
}

// format joins s into one line and quotes it when it contains anything but
// plain characters. Quoting also escapes terminal control characters, which
// can come from a server or a message.
func format(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	plain := func(r rune) bool { return r != '"' && r != '=' && r != ' ' && unicode.IsPrint(r) }
	for _, r := range s {
		if !plain(r) {
			return strconv.Quote(s)
		}
	}
	return s
}

// reset restores the initial state. Test helper only.
func reset() {
	mu.Lock()
	defer mu.Unlock()
	enabled, fields, rows, failed = false, nil, 0, 0
}
