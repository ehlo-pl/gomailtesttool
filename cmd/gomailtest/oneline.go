package main

import (
	"slices"
	"strings"

	"github.com/ehlo-pl/gomailtesttool/internal/common/bootstrap"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// modeConfigured resolves an output mode flag ("oneline" or "quiet") for cmd
// the way the protocol commands do: flag, then environment variable (for
// example SMTPONELINE), then the config file.
func modeConfigured(cmd *cobra.Command, name string) bool {
	flag := cmd.Flags().Lookup(name)
	if flag == nil {
		return false
	}
	protocol, _, _ := strings.Cut(commandName(cmd), " ")

	v := viper.New()
	_ = v.BindPFlag(name, flag)
	_ = v.BindEnv(name, strings.ToUpper(protocol+name))
	if path, err := cmd.Flags().GetString("config"); err == nil {
		_ = bootstrap.LoadConfigFile(v, path) // the command reports a bad file
	}
	return v.GetBool(name)
}

// onelineRequested reports whether --oneline is on the command line. It serves
// invalid flags, which stop the command before modeConfigured is asked.
func onelineRequested(cmd *cobra.Command, args []string) bool {
	set, _ := cmd.Flags().GetBool("oneline")
	return set || slices.Contains(args, "--oneline")
}

// commandName is the command as typed, without the program: "smtp testauth".
func commandName(cmd *cobra.Command) string {
	if _, name, ok := strings.Cut(cmd.CommandPath(), " "); ok {
		return name
	}
	return cmd.CommandPath()
}
