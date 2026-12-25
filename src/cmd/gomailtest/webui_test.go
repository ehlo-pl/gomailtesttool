package main

import (
	"regexp"
	"slices"
	"testing"

	"github.com/ehlo-pl/gomailtesttool/internal/webui"
)

// Every action is either offered by the web interface or withheld on purpose.
func TestWebInterfaceKnowsEveryAction(t *testing.T) {
	for _, cmd := range rootCmd.Commands() {
		if !slices.Contains(webui.Protocols, cmd.Name()) {
			continue
		}
		for _, sub := range cmd.Commands() {
			name := sub.Name()
			_, allowed := webui.Allowed[name]
			if allowed == slices.Contains(webui.Withheld, name) {
				t.Errorf("%s %s: add it to either webui.Allowed or webui.Withheld", cmd.Name(), name)
			}
		}
	}
}

// Flags that name files or hold credentials are easy to forget in the lists of
// the web interface.
func TestWebInterfaceFlags(t *testing.T) {
	ui, err := webui.New(webui.Options{Actions: true, Root: rootCmd})
	if err != nil {
		t.Fatal(err)
	}
	files := regexp.MustCompile(`(?i)\b(file|files|directory|folder path|\.pfx|on disk|path to)\b`)
	secrets := regexp.MustCompile(`(?i)(password|secret|bearer token|access token)`)
	// These only mention files or credentials in their help texts.
	harmless := []string{"authmethod", "logformat", "exportmethod", "pfxpass"}
	n := 0
	ui.VisitFlags(func(action string, name, usage string, secret bool) {
		n++
		if files.MatchString(usage) && !slices.Contains(harmless, name) {
			t.Errorf("%s --%s seems to name a file: %s", action, name, usage)
		}
		if secrets.MatchString(usage) && !secret && !slices.Contains(harmless, name) {
			t.Errorf("%s --%s seems to hold a credential: %s", action, name, usage)
		}
	})
	if n == 0 {
		t.Error("no flags found")
	}
}
