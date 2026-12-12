package quiet

import (
	"fmt"
	"io"
	"log"
	"os"
	"testing"
)

func TestEnableRedirectsAndRowWritesData(t *testing.T) {
	origOut, origErr := os.Stdout, os.Stderr
	t.Cleanup(func() {
		os.Stdout, os.Stderr = origOut, origErr
		log.SetOutput(os.Stderr)
		reset()
	})

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w

	Row("ignored", "when", "disabled")
	Enable()
	if !Enabled() {
		t.Fatal("Enabled() = false after Enable()")
	}

	fmt.Println("noise that must be suppressed")
	fmt.Fprintln(os.Stderr, "stderr noise")
	log.Println("log noise")
	Row("1", "a\tb", "line1\nline2")
	Row("2", "x")
	_ = w.Close()

	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	want := "1\ta b\tline1 line2\n2\tx\n"
	if string(got) != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestCheckConflicts(t *testing.T) {
	tests := []struct {
		name     string
		quiet    bool
		verbose  bool
		logLevel string
		wantErr  bool
	}{
		{"not quiet with verbose", false, true, "DEBUG", false},
		{"quiet alone", true, false, "INFO", false},
		{"quiet empty level", true, false, "", false},
		{"quiet with verbose", true, true, "INFO", true},
		{"quiet with debug", true, false, "debug", true},
		{"quiet with DEBUG", true, false, "DEBUG", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckConflicts(tt.quiet, tt.verbose, tt.logLevel)
			if (err != nil) != tt.wantErr {
				t.Errorf("CheckConflicts() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestRowSuppressedInJSONMode(t *testing.T) {
	origOut, origErr := os.Stdout, os.Stderr
	t.Cleanup(func() {
		os.Stdout, os.Stderr = origOut, origErr
		log.SetOutput(os.Stderr)
		reset()
	})

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w

	Enable()
	UseJSON()
	Row("must", "not", "appear")
	_, _ = fmt.Fprintln(Stdout(), `{"ok":true}`)
	_ = w.Close()

	got, _ := io.ReadAll(r)
	if string(got) != "{\"ok\":true}\n" {
		t.Errorf("output = %q", got)
	}
}
