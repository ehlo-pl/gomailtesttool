package logger

import "log/slog"

// Results writes the rows of one action run under a fixed set of columns. The
// first column is the action, the second the status and the third the mailbox.
// A nil Logger is allowed; all writes are then dropped.
type Results struct {
	logger  Logger
	action  string
	columns []string
	written int
}

// NewResults writes the header if the logger needs one and returns a writer
// for the action's rows.
func NewResults(l Logger, action string, columns []string) *Results {
	if l != nil {
		if shouldWrite, err := l.ShouldWriteHeader(); err != nil {
			slog.Warn("Could not check the result log", "action", action, "error", err)
		} else if shouldWrite {
			if err := l.WriteHeader(columns); err != nil {
				slog.Warn("Could not write the result log header", "action", action, "error", err)
			}
		}
	}
	return &Results{logger: l, action: action, columns: columns}
}

// Write logs one row; it needs one value per column.
func (r *Results) Write(row ...string) {
	if r.logger == nil {
		return
	}
	r.written++
	if err := r.logger.WriteRow(row); err != nil {
		slog.Warn("Could not write the result log row", "action", r.action, "error", err)
	}
}

// Fail logs an error row for a run that ended with err before logging any row.
// values fill the columns from the third one on; the rest stay empty.
func (r *Results) Fail(err error, values ...string) {
	if err == nil || r.written > 0 {
		return
	}
	row := make([]string, len(r.columns))
	row[0], row[1] = r.action, "Error: "+err.Error()
	copy(row[2:], values)
	r.Write(row...)
}
