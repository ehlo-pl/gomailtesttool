package logger

import "github.com/ehlo-pl/gomailtesttool/internal/common/oneline"

// summaryLogger passes everything to the file logger and also feeds the rows
// to the --oneline summary.
type summaryLogger struct {
	Logger
	columns []string
}

// ShouldWriteHeader always asks for the header: the summary needs the column
// names even when the file already has them.
func (l *summaryLogger) ShouldWriteHeader() (bool, error) { return l.columns == nil, nil }

// WriteHeader keeps the column names and writes them only if the file needs it.
func (l *summaryLogger) WriteHeader(columns []string) error {
	l.columns = columns
	needed, err := l.Logger.ShouldWriteHeader()
	if err != nil || !needed {
		return err
	}
	return l.Logger.WriteHeader(columns)
}

func (l *summaryLogger) WriteRow(row []string) error {
	oneline.Record(l.columns, row)
	return l.Logger.WriteRow(row)
}
