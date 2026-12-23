package gmail

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/ehlo-pl/gomailtesttool/internal/common/bootstrap"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/wikicontent"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
)

// NewCmd returns the "gmail" cobra.Command with all action subcommands. Each
// subcommand shares persistent flags (auth, mailbox, output) and adds its own
// action-specific flags.
func NewCmd() *cobra.Command {
	v := viper.New()

	cmd := &cobra.Command{
		Use:   "gmail",
		Short: "Google Workspace / Gmail API operations",
		Long: `Interact with Google Workspace via the Gmail and Calendar APIs.

Supports sending mail, listing, exporting, and deleting messages, plus basic
calendar operations against a Workspace user.

Authentication methods (pick one): --credentials (service account with
domain-wide delegation, impersonating --mailbox), --bearertoken (a pre-obtained
OAuth2 access token), or --oauth (interactive loopback flow).`,
	}

	RegisterPersistentFlags(cmd)
	BindEnvs(v)

	cmd.AddCommand(
		newSendMailCmd(v),
		newDraftCmd(v),
		newGetInboxCmd(v),
		newListFoldersCmd(v),
		newListMailCmd(v),
		newExportMessagesCmd(v),
		newDeleteMessagesCmd(v),
		newGetEventsCmd(v),
		newSendInviteCmd(v),
		newFindTimeSlotCmd(v),
		newGetScheduleCmd(v),
		newTestAuthCmd(v),
		newExportBearerTokenCmd(v),
		newTestConnectCmd(v),
	)

	return cmd
}

// setup runs the shared subcommand lifecycle: bind flags, load the config file,
// build and validate the Config, set up the signal context, initialize loggers,
// and apply the proxy environment. Callers must defer cancel() and close the
// CSV logger.
func setup(cmd *cobra.Command, v *viper.Viper, action string) (*Config, context.Context, context.CancelFunc, *slog.Logger, logger.Logger, error) {
	_ = v.BindPFlags(cmd.Flags())
	_ = v.BindPFlags(cmd.InheritedFlags())

	if err := bootstrap.LoadConfigFile(v, v.GetString("config")); err != nil {
		return nil, nil, nil, nil, nil, err
	}

	config := ConfigFromViper(v)
	config.Action = action

	// "subject" is shared with sendmail/sendinvite, whose default would
	// otherwise narrow the exportmessages search; only use it if provided.
	if action == ActionExportMessages || action == ActionDeleteMessages {
		config.Subject = v.GetString("subject")
	}

	if err := validateConfiguration(config); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("validation failed: %w", err)
	}

	ctx, cancel := bootstrap.SetupSignalContext()

	if err := applyQuiet(config); err != nil {
		cancel()
		return nil, nil, nil, nil, nil, err
	}

	slogger, csvLogger, logErr := bootstrap.InitLoggers("gmailtool", action, config.VerboseMode, config.LogLevel, config.LogFormat)
	if logErr != nil {
		slogger.Warn("Could not initialize file logging", "error", logErr)
	}

	if config.ProxyURL != "" {
		_ = os.Setenv("HTTP_PROXY", config.ProxyURL)
		_ = os.Setenv("HTTPS_PROXY", config.ProxyURL)
	}

	return config, ctx, cancel, slogger, csvLogger, nil
}

func newSendMailCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sendmail",
		Short: "Send an email via the Gmail API",
		RunE: func(cmd *cobra.Command, args []string) error {
			if bt := cmd.Flags().Lookup("body-template"); bt != nil && bt.Changed {
				if cmd.Flags().Lookup("template").Changed {
					return fmt.Errorf("cannot use both --template and --body-template")
				}
				_ = cmd.Flags().Set("template", bt.Value.String())
			}
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionSendMail)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			if err := resolveTemplate(config); err != nil {
				return fmt.Errorf("template failed: %w", err)
			}

			applyDefaultBody(ctx, config, slogger)
			// Default To to the mailbox if no recipients were specified.
			// An .eml template carries its own recipients in the raw message.
			if config.RawEML == nil && len(config.To) == 0 && len(config.Cc) == 0 && len(config.Bcc) == 0 {
				config.To = stringSlice{config.Mailbox}
			}

			if config.Queue.Mode == queue.ModeAlways {
				return enqueueMail(ctx, config, csvLogger)
			}
			svc, err := newGmailService(ctx, config, slogger)
			if err != nil {
				return err
			}
			if config.Queue.Mode == queue.ModeAuto {
				return queue.SendOrQueue(ctx, config.Queue, func() (*queue.Message, error) { return BuildQueued(config) }, csvLogger, slogger,
					func(m *queue.Message, csv logger.Logger) error {
						cfg := *config
						cfg.Prepared = m
						return SendEmail(ctx, svc, &cfg, csv)
					})
			}
			return SendEmail(ctx, svc, config, csvLogger)
		},
	}
	cmd.Flags().String("to", "", "Comma-separated TO recipients (env: GMAILTO)")
	cmd.Flags().String("cc", "", "Comma-separated CC recipients (env: GMAILCC)")
	cmd.Flags().String("bcc", "", "Comma-separated BCC recipients (env: GMAILBCC)")
	cmd.Flags().String("subject", "Automated Tool Notification", "Email subject (env: GMAILSUBJECT)")
	cmd.Flags().String("body", "It's a test message, please ignore", "Email body text (env: GMAILBODY)")
	cmd.Flags().String("body-source", wikicontent.BodySourceStatic, "Body used when no --body, --bodyhtml or --template is given: \"static\" (random built-in sample with the placeholder text as last line, subject taken from the sample unless --subject is given, plus X-Testing, language and encoding headers; default), \"wikipedia\" (random featured article from en.wikipedia.org, preferring ones not yet in this action's default log; subject \"Wikipedia: <title>\" unless --subject is given) or \"rfc\" (random RFC from the IETF archive at rfc-editor.org, same log and subject rules, subject \"RFC <number>: <title>\") or \"poetry\" (random public domain poem from poetrydb.org, same log and subject rules, subject \"Poem: <title> by <author>\") (env: GMAILBODYSOURCE)")
	cmd.Flags().String("body-categories", "", "Comma-separated Wikipedia categories for --body-source wikipedia (\"Category:\" prefix optional); empty uses the built-in list of FA-Class technology and science categories (env: GMAILBODYCATEGORIES)")
	cmd.Flags().String("bodyhtml", "", "HTML body content (env: GMAILBODYHTML)")
	cmd.Flags().String("template", "", "Message template file with Go text/template variables: a .eml file is sent as the complete RFC 822 message; any other extension is used as the HTML body (env: GMAILTEMPLATE)")
	cmd.Flags().StringArray("template-vars", nil, "Template variable in 'key=value' form, referenced as {{.key}} in --template (repeatable) (env: GMAILTEMPLATEVARS)")
	cmd.Flags().String("attachments", "", "Comma-separated file paths to attach (env: GMAILATTACHMENTS)")
	cmd.Flags().String("inline-attachments", "", "Comma-separated file paths to embed inline via cid:<filename> (env: GMAILINLINEATTACHMENTS)")
	cmd.Flags().StringArray("header", nil, "Custom header in 'Name: Value' form (repeatable) (env: GMAILHEADER — comma-separated)")
	cmd.Flags().String("priority", "normal", "Email priority: high, normal, low (env: GMAILPRIORITY)")
	cmd.Flags().Bool("save-to-sent", false, "Save a copy in Sent Mail (Gmail API always saves to Sent Mail automatically; this flag is recorded for consistency) (env: GMAILSAVETOSENT)")
	queue.RegisterSendFlags(cmd, "GMAILQUEUE")
	cmd.Flags().String("body-template", "", "Deprecated alias for --template (env: removed in v4.0.1)")
	_ = cmd.Flags().MarkDeprecated("body-template", "use --template instead")
	return cmd
}

func newDraftCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "draft",
		Short: "Create an email and save it as a draft via the Gmail API (does not send)",
		Long: `Create an email and save it in the mailbox's Drafts without sending it.

Requires the gmail.compose scope (the send-only gmail.send scope is not
sufficient to create a draft).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if bt := cmd.Flags().Lookup("body-template"); bt != nil && bt.Changed {
				if cmd.Flags().Lookup("template").Changed {
					return fmt.Errorf("cannot use both --template and --body-template")
				}
				_ = cmd.Flags().Set("template", bt.Value.String())
			}
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionSaveDraft)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			if err := resolveTemplate(config); err != nil {
				return fmt.Errorf("template failed: %w", err)
			}

			// Default To to the mailbox if no recipients were specified.
			// An .eml template carries its own recipients in the raw message.
			if config.RawEML == nil && len(config.To) == 0 && len(config.Cc) == 0 && len(config.Bcc) == 0 {
				config.To = stringSlice{config.Mailbox}
			}

			svc, err := newGmailService(ctx, config, slogger)
			if err != nil {
				return err
			}
			return SaveDraft(ctx, svc, config, csvLogger)
		},
	}
	cmd.Flags().String("to", "", "Comma-separated TO recipients (env: GMAILTO)")
	cmd.Flags().String("cc", "", "Comma-separated CC recipients (env: GMAILCC)")
	cmd.Flags().String("bcc", "", "Comma-separated BCC recipients (env: GMAILBCC)")
	cmd.Flags().String("subject", "Automated Tool Notification", "Email subject (env: GMAILSUBJECT)")
	cmd.Flags().String("body", "It's a test message, please ignore", "Email body text (env: GMAILBODY)")
	cmd.Flags().String("bodyhtml", "", "HTML body content (env: GMAILBODYHTML)")
	cmd.Flags().String("template", "", "Message template file with Go text/template variables: a .eml file is saved as the complete RFC 822 message; any other extension is used as the HTML body (env: GMAILTEMPLATE)")
	cmd.Flags().StringArray("template-vars", nil, "Template variable in 'key=value' form, referenced as {{.key}} in --template (repeatable) (env: GMAILTEMPLATEVARS)")
	cmd.Flags().String("attachments", "", "Comma-separated file paths to attach (env: GMAILATTACHMENTS)")
	cmd.Flags().String("inline-attachments", "", "Comma-separated file paths to embed inline via cid:<filename> (env: GMAILINLINEATTACHMENTS)")
	cmd.Flags().StringArray("header", nil, "Custom header in 'Name: Value' form (repeatable) (env: GMAILHEADER — comma-separated)")
	cmd.Flags().String("priority", "normal", "Email priority: high, normal, low (env: GMAILPRIORITY)")
	cmd.Flags().String("body-template", "", "Deprecated alias for --template (env: removed in v4.0.1)")
	_ = cmd.Flags().MarkDeprecated("body-template", "use --template instead")
	return cmd
}

func newGetInboxCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:        "getinbox",
		Short:      "List recent inbox messages for a mailbox",
		Deprecated: "use 'listmail --label INBOX' instead",
		RunE: func(cmd *cobra.Command, args []string) error {
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionGetInbox)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			config.Label = "INBOX"

			svc, err := newGmailService(ctx, config, slogger)
			if err != nil {
				return err
			}
			return listMailByLabel(ctx, svc, config, csvLogger)
		},
	}
	cmd.Flags().Int("count", 3, "Number of messages to retrieve (env: GMAILCOUNT)")
	return cmd
}

func newExportMessagesCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "exportmessages",
		Aliases: []string{"searchandexport"},
		Short:   "Search messages by Message-ID, Subject, or a raw Gmail query and export them as .eml files",
		RunE: func(cmd *cobra.Command, args []string) error {
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionExportMessages)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			svc, err := newGmailService(ctx, config, slogger)
			if err != nil {
				return err
			}
			return exportMessages(ctx, svc, config, csvLogger)
		},
	}
	cmd.Flags().String("messageid", "", "Internet Message-ID to search for (env: GMAILMESSAGEID)")
	cmd.Flags().String("subject", "", "Subject substring to search for (env: GMAILSUBJECT)")
	cmd.Flags().String("search", "", "Raw Gmail search query (e.g. 'from:x@y.com newer_than:7d'); overrides --messageid/--subject (env: GMAILSEARCH)")
	cmd.Flags().Int("count", 25, "Maximum number of matching messages to export (env: GMAILCOUNT)")
	cmd.Flags().String("exportdir", "", "Directory under which to create the dated export folder; defaults to the OS temp directory (env: GMAILEXPORTDIR)")
	return cmd
}

func newDeleteMessagesCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "deletemessages",
		Short: "Search messages by Message-ID, Subject, or a raw Gmail query and move them to Trash",
		RunE: func(cmd *cobra.Command, args []string) error {
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionDeleteMessages)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			svc, err := newGmailService(ctx, config, slogger)
			if err != nil {
				return err
			}
			return deleteMessages(ctx, svc, config, csvLogger)
		},
	}
	cmd.Flags().String("messageid", "", "Internet Message-ID to search for (env: GMAILMESSAGEID)")
	cmd.Flags().String("subject", "", "Subject substring to search for (env: GMAILSUBJECT)")
	cmd.Flags().String("search", "", "Raw Gmail search query (e.g. 'from:x@y.com newer_than:7d'); overrides --messageid/--subject (env: GMAILSEARCH)")
	cmd.Flags().Int("count", 25, "Maximum number of matching messages to move to Trash (env: GMAILCOUNT)")
	return cmd
}

func newGetEventsCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "getevents",
		Short: "List upcoming calendar events for a mailbox",
		RunE: func(cmd *cobra.Command, args []string) error {
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionGetEvents)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			svc, err := newCalendarService(ctx, config, slogger)
			if err != nil {
				return err
			}
			return listEvents(ctx, svc, config, csvLogger)
		},
	}
	cmd.Flags().Int("count", 3, "Number of events to retrieve (env: GMAILCOUNT)")
	return cmd
}

func newSendInviteCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sendinvite",
		Short: "Create a calendar event and invite attendees",
		RunE: func(cmd *cobra.Command, args []string) error {
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionSendInvite)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			svc, err := newCalendarService(ctx, config, slogger)
			if err != nil {
				return err
			}
			return createInvite(ctx, svc, config, csvLogger)
		},
	}
	cmd.Flags().String("subject", "Automated Tool Notification", "Calendar event subject (env: GMAILSUBJECT)")
	cmd.Flags().String("start", "", "Start time (RFC3339 or PowerShell sortable format) (env: GMAILSTART)")
	cmd.Flags().String("end", "", "End time (RFC3339 or PowerShell sortable format) (env: GMAILEND)")
	cmd.Flags().String("to", "", "Comma-separated attendee email addresses (env: GMAILTO)")
	return cmd
}

func newGetScheduleCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "getschedule",
		Short: "Check a recipient's free/busy availability via the Calendar API",
		RunE: func(cmd *cobra.Command, args []string) error {
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionGetSchedule)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			svc, err := newCalendarService(ctx, config, slogger)
			if err != nil {
				return err
			}
			return getSchedule(ctx, svc, config, csvLogger)
		},
	}
	cmd.Flags().String("to", "", "Recipient email address to check availability for (env: GMAILTO)")
	cmd.Flags().String("start", "", "Window start time (RFC3339 or PowerShell sortable format, default: now) (env: GMAILSTART)")
	cmd.Flags().String("end", "", "Window end time (RFC3339 or PowerShell sortable format, default: start+24h) (env: GMAILEND)")
	return cmd
}

func newFindTimeSlotCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "findtimeslot",
		Short: "Find free meeting slots in another user's calendar",
		Long: `Search a recipient's calendar for free meeting slots of the given duration.
Busy data is fetched via the Calendar freeBusy API and free slots are computed
client-side, constrained to working hours (08:00-17:00 UTC, Monday-Friday).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionFindTimeSlot)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			svc, err := newCalendarService(ctx, config, slogger)
			if err != nil {
				return err
			}
			return findTimeSlot(ctx, svc, config, csvLogger)
		},
	}
	cmd.Flags().String("to", "", "Recipient email address whose calendar to search (env: GMAILTO)")
	cmd.Flags().Int("duration", 30, "Meeting duration in minutes (env: GMAILDURATION)")
	cmd.Flags().String("start", "", "Window start (RFC3339 or PowerShell sortable format); default: now (env: GMAILSTART)")
	cmd.Flags().String("end", "", "Window end; default: start + 5 working days (env: GMAILEND)")
	cmd.Flags().Int("count", 3, "Maximum number of slots to return (env: GMAILCOUNT)")
	return cmd
}

func newListFoldersCmd(v *viper.Viper) *cobra.Command {
	return &cobra.Command{
		Use:   "listfolders",
		Short: "List Gmail labels (folders) for a mailbox",
		RunE: func(cmd *cobra.Command, args []string) error {
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionListFolders)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			svc, err := newGmailService(ctx, config, slogger)
			if err != nil {
				return err
			}
			return listLabels(ctx, svc, config, csvLogger)
		},
	}
}

func newListMailCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "listmail",
		Short: "List messages from a Gmail label (default: INBOX)",
		RunE: func(cmd *cobra.Command, args []string) error {
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionListMail)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			if config.Label == "" {
				config.Label = "INBOX"
			}

			svc, err := newGmailService(ctx, config, slogger)
			if err != nil {
				return err
			}
			return listMailByLabel(ctx, svc, config, csvLogger)
		},
	}
	cmd.Flags().String("label", "INBOX", "Gmail label ID to list messages from (e.g. INBOX, SENT, DRAFT) (env: GMAILLABEL)")
	cmd.Flags().Int("count", 3, "Number of messages to retrieve (env: GMAILCOUNT)")
	return cmd
}

func newTestAuthCmd(v *viper.Viper) *cobra.Command {
	return &cobra.Command{
		Use:   "testauth",
		Short: "Verify authentication and impersonation via GetProfile",
		RunE: func(cmd *cobra.Command, args []string) error {
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionTestAuth)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			svc, err := newGmailService(ctx, config, slogger)
			if err != nil {
				return err
			}
			return testAuth(ctx, svc, config, csvLogger)
		},
	}
}

func newTestConnectCmd(v *viper.Viper) *cobra.Command {
	return &cobra.Command{
		Use:   "testconnect",
		Short: "Probe network/TLS reachability to the Gmail API endpoint (no credentials)",
		Long: `Perform an unauthenticated HTTP/TLS probe against https://gmail.googleapis.com.

No credentials, mailbox, or auth flags are required. Any HTTP response
(401 is expected) confirms the endpoint is reachable. Because Gmail is a global
service, this test cannot verify authentication or permissions — its value is
catching proxy/firewall blocks and TLS interception (an unexpected certificate
Issuer indicates a TLS-intercepting proxy). Use --proxy to route through a proxy.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = v.BindPFlags(cmd.Flags())
			_ = v.BindPFlags(cmd.InheritedFlags())

			if err := bootstrap.LoadConfigFile(v, v.GetString("config")); err != nil {
				return err
			}

			config := ConfigFromViper(v)
			config.Action = ActionTestConnect

			if err := validateTestConnectConfiguration(config); err != nil {
				return fmt.Errorf("validation failed: %w", err)
			}

			ctx, cancel := bootstrap.SetupSignalContext()
			defer cancel()

			if err := applyQuiet(config); err != nil {
				return err
			}

			slogger, csvLogger, logErr := bootstrap.InitLoggers("gmailtool", ActionTestConnect, config.VerboseMode, config.LogLevel, config.LogFormat)
			if logErr != nil {
				slogger.Warn("Could not initialize file logging", "error", logErr)
			}
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			return testConnect(ctx, config, csvLogger, slogger)
		},
	}
}

func newExportBearerTokenCmd(v *viper.Viper) *cobra.Command {
	return &cobra.Command{
		Use:   "exportbearertoken",
		Short: "Acquire and print an access token from the configured credential",
		RunE: func(cmd *cobra.Command, args []string) error {
			config, ctx, cancel, slogger, csvLogger, err := setup(cmd, v, ActionExportBearerToken)
			if err != nil {
				return err
			}
			defer cancel()
			if csvLogger != nil {
				defer func() { _ = csvLogger.Close() }()
			}

			return exportBearerToken(ctx, config, slogger, csvLogger)
		},
	}
}
