package jmap

import (
	"fmt"

	"github.com/ehlo-pl/gomailtesttool/internal/common/bootstrap"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/wikicontent"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// NewCmd returns the "jmap" cobra.Command with all action subcommands.
// Each subcommand shares persistent flags (server, auth, TLS, output).
func NewCmd() *cobra.Command {
	v := viper.New()

	cmd := &cobra.Command{
		Use:   "jmap",
		Short: "JMAP server connectivity and authentication testing",
		Long: `Test JMAP server connectivity, authentication, and mailbox listing.

Uses HTTPS with Bearer or Basic authentication. Supports connect-address override
for load balancer testing and JMAP session discovery per RFC 8620.

Environment variables use the JMAP prefix (e.g. JMAPHOST, JMAPPORT, JMAPUSERNAME).`,
	}

	RegisterPersistentFlags(cmd)
	BindEnvs(v)

	cmd.AddCommand(
		newTestConnectCmd(v),
		newTestAuthCmd(v),
		newListFoldersCmd(v),
		newListMailCmd(v),
		newSendMailCmd(v),
		newExportMessagesCmd(v),
		newDeleteMessagesCmd(v),
	)

	return cmd
}

func newTestConnectCmd(v *viper.Viper) *cobra.Command {
	return &cobra.Command{
		Use:   "testconnect",
		Short: "Test JMAP server connectivity and discover session",
		Long: `Connect to the JMAP server and verify connectivity by fetching and parsing
the JMAP session object from the well-known discovery URL (/.well-known/jmap).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = v.BindPFlags(cmd.Flags())
			_ = v.BindPFlags(cmd.InheritedFlags())

			if err := bootstrap.LoadConfigFile(v, v.GetString("config")); err != nil {
				return err
			}

			config := ConfigFromViper(v)
			config.Action = ActionTestConnect

			if err := validateConfiguration(config); err != nil {
				return fmt.Errorf("validation failed: %w\n\nRun '%s --help' for usage", err, cmd.CommandPath())
			}

			ctx, cancel := bootstrap.SetupSignalContext()
			defer cancel()

			if err := applyQuiet(config); err != nil {
				return err
			}

			slogger, csvLogger, logErr := bootstrap.InitLoggers("jmaptool", ActionTestConnect, config.VerboseMode, config.LogLevel, config.LogFormat)
			if logErr != nil {
				slogger.Warn("Could not initialize file logging", "error", logErr)
			}
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			logger.LogInfo(slogger, "JMAP Testing Tool started", "action", config.Action, "host", config.Host, "port", config.Port)

			if err := testConnect(ctx, config, csvLogger, slogger); err != nil {
				logger.LogDebug(slogger, "Action failed", "error", err)
				return err
			}

			logger.LogInfo(slogger, "Action completed successfully")
			return nil
		},
	}
}

func newTestAuthCmd(v *viper.Viper) *cobra.Command {
	return &cobra.Command{
		Use:   "testauth",
		Short: "Test JMAP authentication",
		Long: `Authenticate to the JMAP server using the configured credentials and auth method.
Supports Bearer token (--accesstoken) and Basic auth (--username + --password).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = v.BindPFlags(cmd.Flags())
			_ = v.BindPFlags(cmd.InheritedFlags())

			if err := bootstrap.LoadConfigFile(v, v.GetString("config")); err != nil {
				return err
			}

			config := ConfigFromViper(v)
			config.Action = ActionTestAuth

			if err := validateConfiguration(config); err != nil {
				return fmt.Errorf("validation failed: %w\n\nRun '%s --help' for usage", err, cmd.CommandPath())
			}

			ctx, cancel := bootstrap.SetupSignalContext()
			defer cancel()

			if err := applyQuiet(config); err != nil {
				return err
			}

			slogger, csvLogger, logErr := bootstrap.InitLoggers("jmaptool", ActionTestAuth, config.VerboseMode, config.LogLevel, config.LogFormat)
			if logErr != nil {
				slogger.Warn("Could not initialize file logging", "error", logErr)
			}
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			logger.LogInfo(slogger, "JMAP Testing Tool started", "action", config.Action, "host", config.Host, "port", config.Port)

			if err := testAuth(ctx, config, csvLogger, slogger); err != nil {
				logger.LogDebug(slogger, "Action failed", "error", err)
				return err
			}

			logger.LogInfo(slogger, "Action completed successfully")
			return nil
		},
	}
}

func newListFoldersCmd(v *viper.Viper) *cobra.Command {
	return &cobra.Command{
		Use:     "listfolders",
		Aliases: []string{"getmailboxes"},
		Short:   "List JMAP mailboxes (folders) with message counts",
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = v.BindPFlags(cmd.Flags())
			_ = v.BindPFlags(cmd.InheritedFlags())

			if err := bootstrap.LoadConfigFile(v, v.GetString("config")); err != nil {
				return err
			}

			config := ConfigFromViper(v)
			config.Action = ActionListFolders

			if err := validateConfiguration(config); err != nil {
				return fmt.Errorf("validation failed: %w", err)
			}

			ctx, cancel := bootstrap.SetupSignalContext()
			defer cancel()

			if err := applyQuiet(config); err != nil {
				return err
			}

			slogger, csvLogger, logErr := bootstrap.InitLoggers("jmaptool", ActionListFolders, config.VerboseMode, config.LogLevel, config.LogFormat)
			if logErr != nil {
				slogger.Warn("Could not initialize file logging", "error", logErr)
			}
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			return listFolders(ctx, config, csvLogger, slogger)
		},
	}
}

func newListMailCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "listmail",
		Short: "List recent inbox messages",
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = v.BindPFlags(cmd.Flags())
			_ = v.BindPFlags(cmd.InheritedFlags())

			if err := bootstrap.LoadConfigFile(v, v.GetString("config")); err != nil {
				return err
			}

			config := ConfigFromViper(v)
			config.Action = ActionListMail

			if err := validateConfiguration(config); err != nil {
				return fmt.Errorf("validation failed: %w", err)
			}

			ctx, cancel := bootstrap.SetupSignalContext()
			defer cancel()

			if err := applyQuiet(config); err != nil {
				return err
			}

			slogger, csvLogger, logErr := bootstrap.InitLoggers("jmaptool", ActionListMail, config.VerboseMode, config.LogLevel, config.LogFormat)
			if logErr != nil {
				slogger.Warn("Could not initialize file logging", "error", logErr)
			}
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			return listMail(ctx, config, csvLogger, slogger)
		},
	}
	cmd.Flags().Int("count", 3, "Number of messages to retrieve (env: JMAPCOUNT)")
	return cmd
}

func newSendMailCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sendmail",
		Short: "Send an email via JMAP",
		RunE: func(cmd *cobra.Command, args []string) error {
			if bt := cmd.Flags().Lookup("body-template"); bt != nil && bt.Changed {
				if cmd.Flags().Lookup("template").Changed {
					return fmt.Errorf("cannot use both --template and --body-template")
				}
				_ = cmd.Flags().Set("template", bt.Value.String())
			}
			_ = v.BindPFlags(cmd.Flags())
			_ = v.BindPFlags(cmd.InheritedFlags())

			if err := bootstrap.LoadConfigFile(v, v.GetString("config")); err != nil {
				return err
			}

			config := ConfigFromViper(v)
			config.Action = ActionSendMail

			if err := validateConfiguration(config); err != nil {
				return fmt.Errorf("validation failed: %w", err)
			}

			ctx, cancel := bootstrap.SetupSignalContext()
			defer cancel()

			if err := applyQuiet(config); err != nil {
				return err
			}

			slogger, csvLogger, logErr := bootstrap.InitLoggers("jmaptool", ActionSendMail, config.VerboseMode, config.LogLevel, config.LogFormat)
			if logErr != nil {
				slogger.Warn("Could not initialize file logging", "error", logErr)
			}
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			if err := resolveTemplate(config, slogger); err != nil {
				return fmt.Errorf("template failed: %w", err)
			}

			applyDefaultBody(ctx, config, slogger)
			if config.Queue.Mode == queue.ModeAlways {
				return enqueueMail(ctx, config, csvLogger, slogger)
			}
			if config.Queue.Mode == queue.ModeAuto {
				return queue.SendOrQueue(ctx, config.Queue, func() (*queue.Message, error) { return BuildQueued(config, slogger) }, csvLogger, slogger,
					func(m *queue.Message, csv logger.Logger) error {
						cfg := *config
						cfg.Prepared = m
						return sendMail(ctx, &cfg, csv, slogger)
					})
			}
			return sendMail(ctx, config, csvLogger, slogger)
		},
	}
	cmd.Flags().String("to", "", "Comma-separated TO recipients (env: JMAPTO)")
	cmd.Flags().String("cc", "", "Comma-separated CC recipients (env: JMAPCC)")
	cmd.Flags().String("bcc", "", "Comma-separated BCC recipients (env: JMAPBCC)")
	cmd.Flags().String("subject", "Automated Tool Notification", "Email subject (env: JMAPSUBJECT)")
	cmd.Flags().String("body", "It's a test message, please ignore", "Email body text (env: JMAPBODY)")
	cmd.Flags().String("body-source", wikicontent.BodySourceStatic, "Body used when no --body, --bodyhtml or --template is given: \"static\" (random built-in sample with the placeholder text as last line, subject taken from the sample unless --subject is given, plus X-Testing, language and encoding headers; default), \"wikipedia\" (random featured article from en.wikipedia.org, preferring ones not yet in this action's default log; subject \"Wikipedia: <title>\" unless --subject is given) or \"rfc\" (random RFC from the IETF archive at rfc-editor.org, same log and subject rules, subject \"RFC <number>: <title>\") or \"poetry\" (random public domain poem from poetrydb.org, same log and subject rules, subject \"Poem: <title> by <author>\") (env: JMAPBODYSOURCE)")
	cmd.Flags().String("body-categories", "", "Comma-separated Wikipedia categories for --body-source wikipedia (\"Category:\" prefix optional); empty uses the built-in list of FA-Class technology and science categories (env: JMAPBODYCATEGORIES)")
	cmd.Flags().String("messageid", "", "Complete Message-ID value to use in the imported RFC 5322 message (env: JMAPMESSAGEID)")
	cmd.Flags().String("messageidsuffix", "", "Domain suffix for the generated Message-ID (env: JMAPMESSAGEIDSUFFIX)")
	cmd.Flags().String("bodyhtml", "", "HTML body content (env: JMAPBODYHTML)")
	cmd.Flags().String("attachments", "", "Comma-separated file paths to attach (env: JMAPATTACHMENTS)")
	cmd.Flags().String("inline-attachments", "", "Comma-separated file paths to embed inline via cid:<filename> (env: JMAPINLINEATTACHMENTS)")
	cmd.Flags().String("template", "", "Message template file with Go text/template variables: a .eml file has its recognised fields (From/To/Cc/Bcc/Subject/bodies) mapped to JMAP Email/set; any other extension is used as the HTML body (env: JMAPTEMPLATE)")
	cmd.Flags().StringArray("template-vars", nil, "Template variable in 'key=value' form, referenced as {{.key}} in --template (repeatable) (env: JMAPTEMPLATEVARS)")
	cmd.Flags().Bool("save-to-sent", false, "Place the sent message in the Sent mailbox (JMAP mailboxIds) (env: JMAPSAVETOSENT)")
	queue.RegisterSendFlags(cmd, "JMAPQUEUE")
	cmd.Flags().String("body-template", "", "Deprecated alias for --template (env: removed in v4.0.1)")
	_ = cmd.Flags().MarkDeprecated("body-template", "use --template instead")
	return cmd
}

func newExportMessagesCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "exportmessages",
		Short: "Search messages by Message-ID and/or Subject and export as .eml files",
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = v.BindPFlags(cmd.Flags())
			_ = v.BindPFlags(cmd.InheritedFlags())

			if err := bootstrap.LoadConfigFile(v, v.GetString("config")); err != nil {
				return err
			}

			config := ConfigFromViper(v)
			config.Action = ActionExportMessages
			// Only use subject if explicitly provided (avoid default value narrowing search).
			config.Subject = v.GetString("subject")

			if err := validateConfiguration(config); err != nil {
				return fmt.Errorf("validation failed: %w", err)
			}

			ctx, cancel := bootstrap.SetupSignalContext()
			defer cancel()

			if err := applyQuiet(config); err != nil {
				return err
			}

			slogger, csvLogger, logErr := bootstrap.InitLoggers("jmaptool", ActionExportMessages, config.VerboseMode, config.LogLevel, config.LogFormat)
			if logErr != nil {
				slogger.Warn("Could not initialize file logging", "error", logErr)
			}
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			return exportMessages(ctx, config, csvLogger, slogger)
		},
	}
	cmd.Flags().String("messageid", "", "Internet Message-ID to search for (env: JMAPMESSAGEID)")
	cmd.Flags().String("subject", "", "Subject substring to search for (env: JMAPSUBJECT)")
	cmd.Flags().Int("count", 25, "Maximum number of messages to export (env: JMAPCOUNT)")
	cmd.Flags().String("exportdir", "", "Directory for export folder (defaults to OS temp dir) (env: JMAPEXPORTDIR)")
	cmd.Flags().Bool("delete", false, "Delete each message after it has been exported (env: JMAPDELETE)")
	return cmd
}

func newDeleteMessagesCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "deletemessages",
		Short: "Delete messages matching a Message-ID and/or subject",
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = v.BindPFlags(cmd.Flags())
			_ = v.BindPFlags(cmd.InheritedFlags())
			if err := bootstrap.LoadConfigFile(v, v.GetString("config")); err != nil {
				return err
			}
			config := ConfigFromViper(v)
			config.Action = ActionDeleteMessages
			config.Subject = v.GetString("subject")
			if err := validateConfiguration(config); err != nil {
				return fmt.Errorf("validation failed: %w", err)
			}
			ctx, cancel := bootstrap.SetupSignalContext()
			defer cancel()
			if err := applyQuiet(config); err != nil {
				return err
			}

			slogger, csvLogger, logErr := bootstrap.InitLoggers("jmaptool", ActionDeleteMessages, config.VerboseMode, config.LogLevel, config.LogFormat)
			if logErr != nil {
				slogger.Warn("Could not initialize file logging", "error", logErr)
			}
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}
			return exportMessages(ctx, config, csvLogger, slogger)
		},
	}
	cmd.Flags().String("messageid", "", "Internet Message-ID to search for (env: JMAPMESSAGEID)")
	cmd.Flags().String("subject", "", "Subject substring to search for (env: JMAPSUBJECT)")
	cmd.Flags().Int("count", 25, "Maximum number of messages to delete (env: JMAPCOUNT)")
	return cmd
}
