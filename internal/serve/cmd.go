package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/ehlo-pl/gomailtesttool/internal/common/bootstrap"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/ews"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/gmail"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/msgraph"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/smtp"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"github.com/ehlo-pl/gomailtesttool/internal/queuecmd"
	msgraphsdk "github.com/microsoftgraph/msgraph-sdk-go"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	gmailapi "google.golang.org/api/gmail/v1"
)

// NewCmd returns the "serve" cobra.Command.
func NewCmd() *cobra.Command {
	v := viper.New()

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start an HTTP and/or MCP server for sending emails",
		Long: `Start a server that exposes email sending endpoints over HTTP REST and MCP.

Credentials are loaded from environment variables at startup (SMTP*, MSGRAPH*, EWS*, GMAIL*).
Each request carries only message content — no credentials in request bodies.

HTTP endpoints:
  GET  /health           health check
  POST /smtp/sendmail    send email via SMTP
  POST /msgraph/sendmail send email via Microsoft Graph
  POST /ews/sendmail     send email via EWS
  POST /gmail/sendmail   send email via the Gmail API
  GET  /queue            totals of the message queue (with --queue)
  GET  /queue/{id}       delivery state of a queued message (with --queue)

All non-health endpoints require the X-API-Key header.

With --queue, SMTP messages are stored in a persistent queue and delivered in the
background; they survive restarts and mail server outages. The other backends still
send at once. See 'gomailtest queue --help'.

The same sendmail capabilities are also exposed over MCP (Model Context Protocol):
  - Streamable HTTP at POST /mcp on the HTTP server (behind X-API-Key), enabled by
    default; disable with --mcp=false.
  - stdio, via --mcp-stdio, for local AI clients (e.g. Claude Desktop/Code) that
    launch this binary as a subprocess. In stdio mode no HTTP server is started
    and no API key is required.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = v.BindPFlags(cmd.Flags())
			_ = v.BindPFlags(cmd.InheritedFlags())

			configPath := v.GetString("config")
			if err := bootstrap.LoadConfigFile(v, configPath); err != nil {
				return err
			}

			cfg := &Config{
				Port:      v.GetInt("port"),
				Listen:    v.GetString("listen"),
				APIKey:    v.GetString("api-key"),
				EnableMCP: v.GetBool("mcp"),
			}
			mcpStdio := v.GetBool("mcp-stdio")

			// In stdio MCP mode, stdout is the JSON-RPC channel. Preserve it for
			// the transport, then repoint the process's stdout to stderr so the
			// reused send functions' progress output and the CSV "Logging to:"
			// banner cannot corrupt the protocol. This MUST happen before any
			// logging is initialised (InitLoggers prints that banner).
			var mcpStdout io.WriteCloser
			if mcpStdio {
				mcpStdout = nopWriteCloser{os.Stdout}
				os.Stdout = os.Stderr
			}

			// The API key guards network exposure; stdio mode is a local
			// subprocess with no listening socket, so it is not required there.
			if !mcpStdio && cfg.APIKey == "" {
				return fmt.Errorf("--api-key (or SERVE_API_KEY env var) is required")
			}

			ctx, cancel := bootstrap.SetupSignalContext()
			defer cancel()

			// slog writes to stderr in both modes. The CSV file logger (whose
			// stdout banner is unsafe for stdio) is only initialised for HTTP mode.
			var slogger *slog.Logger
			if mcpStdio {
				slogger = logger.SetupLogger(false, "INFO")
			} else {
				slogger, _, _ = bootstrap.InitLoggers("servetool", "serve", false, "INFO", "csv")
			}

			// Load SMTP base config from SMTP* env vars, with defaults from the
			// "smtp" section of --config (if provided).
			smtpBase, err := queuecmd.LoadSMTPConfig(configPath)
			if err != nil {
				return err
			}
			if smtpBase.Host == "" {
				slogger.Warn("SMTPHOST not set — POST /smtp/sendmail will return 503")
				smtpBase = nil
			}

			// Load MS Graph base config and create client — resolve all values before
			// calling New() so the constructor receives the final state directly.
			// Defaults come from the "msgraph" section of --config (if provided).
			var msgraphBase *msgraph.Config
			var graphClient *msgraphsdk.GraphServiceClient

			msgraphViper := viper.New()
			msgraph.BindEnvs(msgraphViper)
			if err := bootstrap.LoadConfigFileSection(msgraphViper, configPath, "msgraph"); err != nil {
				return err
			}
			loadedBase := msgraph.ConfigFromViper(msgraphViper)
			loadedBase.Action = msgraph.ActionSendMail

			if loadedBase.TenantID == "" || loadedBase.ClientID == "" {
				slogger.Warn("MSGRAPHTENANTID or MSGRAPHCLIENTID not set — POST /msgraph/sendmail will return 503")
			} else if loadedBase.Delegated && loadedBase.BearerToken == "" {
				// Delegated device-code/browser flows need an interactive sign-in,
				// which would block headless server startup on a console prompt.
				slogger.Warn("MSGRAPHDELEGATED requires an interactive sign-in the server cannot perform — set MSGRAPHBEARERTOKEN or unset MSGRAPHDELEGATED; POST /msgraph/sendmail will return 503")
			} else {
				if loadedBase.ProxyURL != "" {
					os.Setenv("HTTP_PROXY", loadedBase.ProxyURL)  //nolint:errcheck
					os.Setenv("HTTPS_PROXY", loadedBase.ProxyURL) //nolint:errcheck
				}
				gc, err := msgraph.NewGraphServiceClient(ctx, loadedBase, slogger)
				if err != nil {
					slogger.Warn("MS Graph client init failed — POST /msgraph/sendmail will return 503", "error", err)
				} else {
					msgraphBase = loadedBase
					graphClient = gc
				}
			}

			// Load EWS base config from EWS* env vars, with defaults from the
			// "ews" section of --config (if provided). Validate it as for
			// testauth (host + credentials, auth method resolved) — recipients
			// and content are validated per request.
			var ewsBase *ews.Config
			ewsViper := viper.New()
			ews.BindEnvs(ewsViper)
			if err := bootstrap.LoadConfigFileSection(ewsViper, configPath, "ews"); err != nil {
				return err
			}
			loadedEWS := ews.ConfigFromViper(ewsViper)
			loadedEWS.Action = ews.ActionTestAuth
			if loadedEWS.Host == "" {
				slogger.Warn("EWSHOST not set — POST /ews/sendmail will return 503")
			} else if err := ews.ValidateConfig(loadedEWS); err != nil {
				slogger.Warn("EWS configuration invalid — POST /ews/sendmail will return 503", "error", err)
			} else {
				loadedEWS.Action = ews.ActionSendMail
				ewsBase = loadedEWS
			}

			// Load Gmail base config from GMAIL* env vars, with defaults from the
			// "gmail" section of --config (if provided), and build the Gmail
			// service once. Service-account and bearer-token auth make no
			// network call until the first send.
			var gmailBase *gmail.Config
			var gmailSvc *gmailapi.Service
			gmailViper := viper.New()
			gmail.BindEnvs(gmailViper)
			if err := bootstrap.LoadConfigFileSection(gmailViper, configPath, "gmail"); err != nil {
				return err
			}
			loadedGmail := gmail.ConfigFromViper(gmailViper)
			loadedGmail.Action = gmail.ActionSendMail
			switch {
			case loadedGmail.CredentialsFile == "" && loadedGmail.BearerToken == "" && !loadedGmail.OAuth:
				slogger.Warn("GMAILCREDENTIALS or GMAILBEARERTOKEN not set — POST /gmail/sendmail will return 503")
			case loadedGmail.OAuth:
				// The interactive OAuth loopback flow opens a browser, which a
				// headless server cannot do.
				slogger.Warn("GMAILOAUTH requires an interactive sign-in the server cannot perform — use GMAILCREDENTIALS (service account) or GMAILBEARERTOKEN; POST /gmail/sendmail will return 503")
			default:
				if err := gmail.ValidateConfig(loadedGmail); err != nil {
					slogger.Warn("Gmail configuration invalid — POST /gmail/sendmail will return 503", "error", err)
					break
				}
				if loadedGmail.ProxyURL != "" {
					os.Setenv("HTTP_PROXY", loadedGmail.ProxyURL)  //nolint:errcheck
					os.Setenv("HTTPS_PROXY", loadedGmail.ProxyURL) //nolint:errcheck
				}
				svc, err := gmail.NewGmailService(ctx, loadedGmail, slogger)
				if err != nil {
					slogger.Warn("Gmail client init failed — POST /gmail/sendmail will return 503", "error", err)
					break
				}
				gmailBase = loadedGmail
				gmailSvc = svc
			}

			srv := New(cfg, smtpBase, msgraphBase, graphClient, ewsBase, gmailBase, gmailSvc, slogger)
			if v.GetBool("queue") {
				stop, err := startQueue(ctx, v, srv, smtpBase, mcpStdio, slogger)
				if err != nil {
					return err
				}
				// Runs after the server has stopped accepting messages.
				defer stop()
			}
			if mcpStdio {
				return srv.RunMCPStdio(ctx, os.Stdin, mcpStdout)
			}
			return srv.Run(ctx)
		},
	}

	cmd.Flags().Int("port", 8080, "HTTP listen port (env: SERVE_PORT)")
	cmd.Flags().String("listen", "127.0.0.1", "Bind address; use 0.0.0.0 to listen on all interfaces (env: SERVE_LISTEN)")
	cmd.Flags().String("api-key", "", "Required X-API-Key header value (env: SERVE_API_KEY)")
	cmd.Flags().Bool("mcp", true, "Mount the MCP (Streamable HTTP) endpoint at /mcp on the HTTP server (env: SERVE_MCP)")
	cmd.Flags().Bool("mcp-stdio", false, "Run as an MCP server over stdio instead of the HTTP server; no API key required (env: SERVE_MCP_STDIO)")

	cmd.Flags().Bool("queue", false, "Store SMTP messages in a persistent queue, answer 202 at once and deliver them in the background (env: SERVE_QUEUE)")
	cmd.Flags().Int("queue-max", 10000, "Refuse new messages with 503 while this many are waiting; 0 = unlimited (env: SERVE_QUEUE_MAX)")
	queuecmd.RegisterDBFlag(cmd)
	queuecmd.RegisterWorkerFlags(cmd)

	queuecmd.BindEnvs(v)
	_ = v.BindEnv("queue", "SERVE_QUEUE")
	_ = v.BindEnv("queue-max", "SERVE_QUEUE_MAX")
	_ = v.BindEnv("port", "SERVE_PORT")
	_ = v.BindEnv("listen", "SERVE_LISTEN")
	_ = v.BindEnv("api-key", "SERVE_API_KEY")
	_ = v.BindEnv("mcp", "SERVE_MCP")
	_ = v.BindEnv("mcp-stdio", "SERVE_MCP_STDIO")

	return cmd
}

// startQueue switches srv to the persistent queue and starts the delivery
// workers. The returned function stops them, letting sends in progress finish,
// and closes the queue.
func startQueue(ctx context.Context, v *viper.Viper, srv *Server, smtpBase *smtp.Config, stdio bool, slogger *slog.Logger) (stop func(), err error) {
	if smtpBase == nil {
		return nil, errors.New("--queue requires an SMTP server (set SMTPHOST and related env vars)")
	}
	limit := v.GetInt("queue-max")
	if limit < 0 {
		return nil, errors.New("--queue-max must not be negative")
	}
	store, err := queue.Open(ctx, v.GetString("queue-db"))
	if err != nil {
		return nil, err
	}
	var results logger.Logger
	if !stdio { // no CSV logs in stdio mode, as for the MCP tools
		results = queuecmd.OpenResultLog(slogger)
	}
	closeAll := func() {
		if results != nil {
			_ = results.Close()
		}
		_ = store.Close()
	}
	pool, err := queuecmd.NewPool(v, store, smtpBase, false, results, slogger)
	if err != nil {
		closeAll()
		return nil, err
	}
	srv.UseQueue(store, limit, pool.Notify)
	slogger.Info("Queueing enabled for SMTP; other backends send at once",
		"route", smtp.Route(smtpBase), "workers", v.GetInt("queue-workers"))

	poolCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		pool.Run(poolCtx)
	}()
	return func() {
		cancel()
		<-done
		closeAll()
	}, nil
}
