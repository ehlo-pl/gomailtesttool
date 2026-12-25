package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestReportError(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		first     string
		wantFlags bool
	}{
		{"authentication", errors.New("authentication failed: 535 rejected"), "Error: authentication failed: 535 rejected", false},
		{"tls", errors.New("connection failed: x509: expired"), "Error: TLS/certificate problem: connection failed: x509: expired", false},
		{"unknown command", errors.New(`unknown command "x" for "gomailtest"`), `Error: unknown command "x" for "gomailtest"`, false},
		{"missing input", errors.New("validation failed: host is required"), "Error: validation failed: host is required", true},
		{"unrecognised", errors.New("odd"), "Error: odd", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd := &cobra.Command{Use: "demo", Run: func(*cobra.Command, []string) {}}
			cmd.Flags().String("demoflag", "", "a flag")
			var out bytes.Buffer
			reportError(&out, cmd, c.err)
			got := out.String()
			if first, _, _ := strings.Cut(got, "\n"); first != c.first {
				t.Errorf("first line %q, want %q", first, c.first)
			}
			if has := strings.Contains(got, "--demoflag"); has != c.wantFlags {
				t.Errorf("flag list shown = %v, want %v:\n%s", has, c.wantFlags, got)
			}
			if n := strings.Count(got, c.err.Error()); n != 1 {
				t.Errorf("error printed %d times", n)
			}
		})
	}
}

// Cobra must not print errors or usage itself, or they would appear twice.
func TestRootIsSilent(t *testing.T) {
	if !rootCmd.SilenceErrors || !rootCmd.SilenceUsage {
		t.Fatal("rootCmd must set SilenceErrors and SilenceUsage")
	}
}
