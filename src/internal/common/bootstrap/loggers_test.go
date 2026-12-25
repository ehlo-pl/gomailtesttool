package bootstrap

import "testing"

func TestInitLoggers_FileLoggerIsNeverNil(t *testing.T) {
	_, l, err := InitLoggers("testtool", "test", false, "error", "xml")
	if err == nil {
		t.Fatal("invalid format was accepted")
	}
	// What every action does, without checking for nil.
	if needed, err := l.ShouldWriteHeader(); needed || err != nil {
		t.Errorf("ShouldWriteHeader() = %v, %v", needed, err)
	}
	if err := l.WriteRow([]string{"x"}); err != nil {
		t.Error(err)
	}
	if err := l.Close(); err != nil {
		t.Error(err)
	}
}
