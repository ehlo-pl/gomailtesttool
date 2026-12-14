// Package cli implements the hybridtest command tree.
package cli

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/backend"
	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/config"
	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/report"
	"github.com/ehlo-pl/gomailtesttool/apps/HybridTest/internal/suite"
	"github.com/ehlo-pl/gomailtesttool/internal/common/bootstrap"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/version"
)

// exitError carries a process exit code.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

// NewRootCmd builds the hybridtest command tree.
func NewRootCmd() *cobra.Command {
	v := viper.New()
	root := &cobra.Command{
		Use:   config.AppName,
		Short: "Test an Exchange hybrid deployment (on-premises + Exchange Online) from the client side",
		Long: `hybridtest checks the functions of an Exchange hybrid deployment the way users and
applications see them, without Exchange admin rights:

  discovery  Autodiscover of on-premises mailboxes, and the redirect of cloud
             mailboxes from on-premises Autodiscover to Exchange Online
  access     logon to every test mailbox (EWS on-premises, Graph in the cloud)
  mailflow   probe messages on-premises <-> Exchange Online (with AuthAs and
             Junk checks), inside each premises, to and from the Internet
  freebusy   an appointment seeded on each side is read from the other side
  meetings   a meeting invitation across premises is accepted and the
             acceptance must reach the organizer

The tests are described in a YAML file (endpoints:, mailboxes:, expect:).
Results go to the console and to <out>/results.json, junit.xml and report.html.
Exit code: 0 all passed, 1 warnings (degraded), 2 failures.

Typical use:
  hybridtest validate --config hybrid.yaml --connect
  hybridtest list     --config hybrid.yaml
  hybridtest run      --config hybrid.yaml
  hybridtest run      --config hybrid.yaml --suite freebusy --out C:\hybrid\run1

Global settings use the HYB environment prefix (HYBCONFIG, HYBOUT, HYBLOGLEVEL).`,
		Version:       version.Get(),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	config.RegisterPersistentFlags(root)
	config.BindEnvs(v)
	root.AddCommand(newRunCmd(v), newListCmd(v), newValidateCmd(v))
	return root
}

// Execute runs the root command and returns the process exit code.
func Execute() int {
	err := NewRootCmd().Execute()
	if err == nil {
		return 0
	}
	var ee *exitError
	if errors.As(err, &ee) {
		if ee.msg != "" {
			fmt.Fprintln(os.Stderr, ee.msg)
		}
		return ee.code
	}
	fmt.Fprintln(os.Stderr, "Error:", err)
	return 2
}

// load binds flags, reads the "hybridtest:" section and the plan, and
// applies --suite.
func load(cmd *cobra.Command, v *viper.Viper) (*config.Config, *config.Plan, error) {
	_ = v.BindPFlags(cmd.Flags())
	_ = v.BindPFlags(cmd.InheritedFlags())
	if err := bootstrap.LoadConfigFileSection(v, v.GetString(config.KeyConfig), config.AppName); err != nil {
		return nil, nil, err
	}
	cfg := config.FromViper(v)
	plan, err := config.LoadPlan(cfg.ConfigFile)
	if err != nil {
		return nil, nil, err
	}
	if err := backend.Check(plan); err != nil {
		return nil, nil, fmt.Errorf("validation failed: %w", err)
	}
	if suites, _ := cmd.Flags().GetStringSlice("suite"); len(suites) > 0 {
		s, err := config.ParseSuites(suites)
		if err != nil {
			return nil, nil, err
		}
		plan.Suites = s
	}
	return cfg, plan, nil
}

func addSelectFlags(cmd *cobra.Command) {
	cmd.Flags().StringSlice("suite", nil, "Suites to run: discovery, access, mailflow, freebusy, meetings, all (repeatable; default: suites: of the config file, else all)")
	cmd.Flags().StringSlice("test", nil, "Only these tests: an ID from 'list', a prefix ending in '*', or a suite name (repeatable)")
}

func selector(cmd *cobra.Command) func(suite.Spec) bool {
	tests, _ := cmd.Flags().GetStringSlice("test")
	return suite.MatchSelector(tests)
}

func newListCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the tests the config file defines",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, plan, err := load(cmd, v)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			for _, sp := range suite.List(plan, selector(cmd)) {
				cross := ""
				if sp.Cross {
					cross = " [hybrid]"
				}
				if _, err := fmt.Fprintf(out, "%-36s %s%s\n", sp.ID, sp.Name, cross); err != nil {
					return err
				}
			}
			return nil
		},
	}
	addSelectFlags(cmd)
	return cmd
}

func newValidateCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Check the config file; with --connect also log on to every mailbox",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, plan, err := load(cmd, v)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			w := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format, args...) }
			w("Config: %s\n\nEndpoints:\n", cfg.ConfigFile)
			for _, name := range plan.EndpointNames() {
				ep := plan.Endpoints[name]
				w("  %-12s %-8s %s\n", name, ep.Protocol, strings.Join(ep.MaskedSettings(), " "))
			}
			w("\nMailboxes:\n")
			for _, g := range []struct {
				role string
				list []*config.Mailbox
			}{{"onprem", plan.OnPrem}, {"cloud", plan.Cloud}, {"external", plan.External}} {
				for _, mb := range g.list {
					w("  %-9s %-12s %s\n", g.role, mb.Name, mb.Address)
				}
			}
			e := plan.Expect
			w("\nExpect: free/busy detail %s, AuthAs %s, not in Junk %v, %d extra header(s)\n",
				orDash(e.FreeBusyDetail), orDash(e.AuthAs), e.NotJunk, len(e.Headers))
			w("Mail flow: timeout %s, warn after %s, poll %s, delete probes %v\n",
				plan.Mailflow.Timeout, plan.Mailflow.WarnAfter, plan.Mailflow.Poll, plan.Mailflow.Delete)
			w("Suites: %s (%d tests)\n", strings.Join(plan.Suites, ", "), len(suite.List(plan, nil)))

			if connect, _ := cmd.Flags().GetBool("connect"); !connect {
				return nil
			}
			w("\nLogon:\n")
			ctx, cancel := bootstrap.SetupSignalContext()
			defer cancel()
			log := logger.SetupLogger(cfg.Verbose, cfg.LogLevel)
			p2 := *plan
			p2.Suites = []string{config.SuiteAccess}
			r := &suite.Runner{Plan: &p2, Backend: backend.New(log), Log: log,
				Progress: func(res suite.Result) { w("  %s\n", report.Line(res)) }}
			if st := suite.Overall(r.Run(ctx)); st == suite.Fail {
				return &exitError{code: 2, msg: "one or more mailboxes could not be opened"}
			}
			return nil
		},
	}
	cmd.Flags().Bool("connect", false, "Also log on to every mailbox to verify credentials and permissions")
	return cmd
}

func newRunCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run the tests and write the reports",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, plan, err := load(cmd, v)
			if err != nil {
				return err
			}
			started := time.Now()
			outDir := cfg.OutDir
			if outDir == "" {
				outDir = "hybridtest-" + started.Format("20060102-150405")
			}
			if err := os.MkdirAll(outDir, 0o750); err != nil {
				return err
			}
			logFile, err := os.OpenFile(filepath.Join(outDir, "run.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			defer func() { _ = logFile.Close() }()
			level := logger.ParseLogLevel(cfg.LogLevel)
			if cfg.Verbose {
				level = slog.LevelDebug
			}
			log := slog.New(slog.NewTextHandler(io.MultiWriter(os.Stderr, logFile), &slog.HandlerOptions{Level: level}))

			sel := selector(cmd)
			specs := suite.List(plan, sel)
			if len(specs) == 0 {
				return errors.New("no tests selected (see 'hybridtest list')")
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "hybridtest %s: %d test(s), suites %s; reports in %s\n\n",
				version.Get(), len(specs), strings.Join(plan.Suites, ", "), outDir)

			ctx, cancel := bootstrap.SetupSignalContext()
			defer cancel()
			r := &suite.Runner{Plan: plan, Backend: backend.New(log), Log: log, Select: sel,
				Progress: func(res suite.Result) { _, _ = fmt.Fprintln(out, report.Line(res)) }}
			results := r.Run(ctx)

			host, _ := os.Hostname()
			run := report.NewRun(version.Get(), host, cfg.ConfigFile, started, time.Now(), results)
			if err := report.WriteText(out, run); err != nil {
				return err
			}
			paths, err := report.WriteAll(outDir, run)
			if err != nil {
				return fmt.Errorf("writing reports: %w", err)
			}
			_, _ = fmt.Fprintf(out, "\nReports: %s\n", strings.Join(paths, ", "))
			if ctx.Err() != nil {
				return &exitError{code: 2, msg: "interrupted"}
			}
			if code := run.ExitCode(); code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
	addSelectFlags(cmd)
	cmd.Flags().String(config.KeyOut, "", "Directory for results.json, junit.xml, report.html and run.log (env: HYBOUT; default: hybridtest-<timestamp>)")
	return cmd
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
