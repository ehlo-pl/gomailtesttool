// Package quiet implements the --quiet mode shared by all protocol actions.
//
// In quiet mode the process produces no terminal output except the data
// emitted by data actions (listmail, listfolders, getevents, ...). Operation
// actions (testconnect, testauth, sendmail, ...) report only through the exit
// code.
//
// Rather than guarding every print call, Enable redirects os.Stdout, os.Stderr
// and the standard log package to the null device, and keeps a handle to the
// real stdout which Row and Stdout write to.
package quiet

import (
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
)

var (
	mu      sync.Mutex
	enabled bool
	jsonOut bool
	noData  bool
	realOut io.Writer
	realErr io.Writer
)

// Enable switches the process into quiet mode. It is idempotent and is never
// undone: the process is expected to exit after the action finishes.
func Enable() {
	mu.Lock()
	defer mu.Unlock()
	mute()
	enabled = true
}

// Mute silences the terminal like Enable, but Enabled stays false. It covers
// the time before Enable, when the command checks its input: warnings are
// dropped, while errors can still be reported on ErrorOutput.
func Mute() {
	mu.Lock()
	defer mu.Unlock()
	mute()
}

func mute() {
	if realOut != nil {
		return
	}
	realOut, realErr = os.Stdout, os.Stderr

	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err == nil {
		os.Stdout = devNull
		os.Stderr = devNull
	}
	log.SetOutput(io.Discard)
}

// ErrorOutput returns the real standard error, also after Mute or Enable.
func ErrorOutput() io.Writer {
	mu.Lock()
	defer mu.Unlock()
	if realErr != nil {
		return realErr
	}
	return os.Stderr
}

// Enabled reports whether quiet mode is active.
func Enabled() bool {
	mu.Lock()
	defer mu.Unlock()
	return enabled
}

// Stdout returns the writer for essential data: the real standard output,
// even when quiet mode has redirected os.Stdout to the null device.
func Stdout() io.Writer {
	mu.Lock()
	defer mu.Unlock()
	if noData {
		return io.Discard
	}
	if enabled && realOut != nil {
		return realOut
	}
	return os.Stdout
}

// SuppressData also drops the data that data actions write to Row and Stdout.
func SuppressData() {
	mu.Lock()
	defer mu.Unlock()
	noData = true
}

// Terminal returns the real standard output, whatever is suppressed.
func Terminal() io.Writer {
	mu.Lock()
	defer mu.Unlock()
	if realOut != nil {
		return realOut
	}
	return os.Stdout
}

// fieldReplacer flattens characters that would break the one-record-per-line,
// tab-separated output format.
var fieldReplacer = strings.NewReplacer("\t", " ", "\r\n", " ", "\n", " ", "\r", " ")

// UseJSON tells quiet mode that data actions print their data as JSON
// (--output json), so the tab-separated Row records are not written.
func UseJSON() {
	mu.Lock()
	defer mu.Unlock()
	jsonOut = true
}

// Row writes one tab-separated record to the real stdout when quiet mode is
// active. When quiet mode is off it does nothing, so it can be placed next to
// the regular human-readable output without a condition.
func Row(fields ...string) {
	mu.Lock()
	skip := !enabled || jsonOut
	mu.Unlock()
	if skip {
		return
	}
	clean := make([]string, len(fields))
	for i, f := range fields {
		clean[i] = fieldReplacer.Replace(f)
	}
	_, _ = fmt.Fprintln(Stdout(), strings.Join(clean, "\t"))
}

// CheckConflicts returns an error when quiet mode is combined with options
// that increase output (verbose mode or debug log level).
func CheckConflicts(quiet, verbose bool, logLevel string) error {
	if !quiet {
		return nil
	}
	if verbose {
		return fmt.Errorf("--quiet cannot be combined with --verbose")
	}
	if strings.EqualFold(strings.TrimSpace(logLevel), "debug") {
		return fmt.Errorf("--quiet cannot be combined with --loglevel debug")
	}
	return nil
}

// reset restores the initial state. Test helper only.
func reset() {
	mu.Lock()
	defer mu.Unlock()
	enabled = false
	jsonOut = false
	noData = false
	realOut = nil
	realErr = nil
}
