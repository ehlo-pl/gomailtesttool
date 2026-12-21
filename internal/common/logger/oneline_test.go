package logger

import "testing"

type fakeLogger struct {
	needsHeader   bool
	headers, rows int
}

func (f *fakeLogger) WriteHeader([]string) error       { f.headers++; return nil }
func (f *fakeLogger) WriteRow([]string) error          { f.rows++; return nil }
func (f *fakeLogger) Close() error                     { return nil }
func (f *fakeLogger) ShouldWriteHeader() (bool, error) { return f.needsHeader, nil }

// The summary needs the column names even when the file already has a header,
// and the file must not get a second one.
func TestSummaryLoggerHeader(t *testing.T) {
	for _, needsHeader := range []bool{true, false} {
		file := &fakeLogger{needsHeader: needsHeader}
		l := &summaryLogger{Logger: file}
		if ask, _ := l.ShouldWriteHeader(); !ask {
			t.Error("summary logger did not ask for the columns")
		}
		if err := l.WriteHeader([]string{"Action"}); err != nil {
			t.Fatal(err)
		}
		if err := l.WriteRow([]string{"x"}); err != nil {
			t.Fatal(err)
		}
		if (file.headers == 1) != needsHeader || file.rows != 1 || len(l.columns) != 1 {
			t.Errorf("needsHeader=%v: headers=%d rows=%d columns=%v", needsHeader, file.headers, file.rows, l.columns)
		}
	}
}
