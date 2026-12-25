package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
)

// Every protocol in the build must offer --oneline.
func TestOnelineOnEveryProtocol(t *testing.T) {
	for _, name := range []string{"smtp", "imap", "pop3", "jmap", "ews", "msgraph", "gmail"} {
		cmd, _, err := rootCmd.Find([]string{name})
		if err != nil || cmd == rootCmd {
			continue // not part of this protocol-subset build
		}
		if cmd.PersistentFlags().Lookup("oneline") == nil {
			t.Errorf("%s has no --oneline flag", name)
		}
	}
}

func TestOnelineRequested(t *testing.T) {
	cmd := &cobra.Command{Use: "demo"}
	cmd.Flags().Bool("oneline", false, "")
	if onelineRequested(cmd, []string{"--host", "x"}) {
		t.Error("requested without the flag")
	}
	if !onelineRequested(cmd, []string{"--bogus", "--oneline"}) {
		t.Error("flag after an invalid one was missed")
	}
	if err := cmd.Flags().Set("oneline", "true"); err != nil {
		t.Fatal(err)
	}
	if !onelineRequested(cmd, nil) {
		t.Error("parsed flag was missed")
	}
}

func TestModeConfigured(t *testing.T) {
	file := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(file, []byte("oneline: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, env string
		args      []string
		want      bool
	}{
		{"default", "", nil, false},
		{"flag", "", []string{"--oneline"}, true},
		{"environment", "true", nil, true},
		{"flag beats environment", "true", []string{"--oneline=false"}, false},
		{"config file", "", []string{"--config", file}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("DEMOONELINE", c.env)
			got := false
			root := &cobra.Command{Use: "gomailtest"}
			root.PersistentFlags().String("config", "", "")
			proto := &cobra.Command{Use: "demo"}
			proto.PersistentFlags().Bool("oneline", false, "")
			proto.AddCommand(&cobra.Command{Use: "act", Run: func(cmd *cobra.Command, _ []string) { got = modeConfigured(cmd, "oneline") }})
			root.AddCommand(proto)
			root.SetArgs(append([]string{"demo", "act"}, c.args...))
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}
