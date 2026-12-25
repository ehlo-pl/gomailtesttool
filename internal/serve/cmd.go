package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/ehlo-pl/gomailtesttool/internal/backends"
	"github.com/ehlo-pl/gomailtesttool/internal/common/bootstrap"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"github.com/ehlo-pl/gomailtesttool/internal/queuecmd"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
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
  GET  /queue            totals of the message queue (unless --queue=off)
  GET  /queue/{id}       delivery state of a queued message (unless --queue=off)
  GET  /ui/              web interface for a browser (unless --ui=false)

All non-health endpoints require the X-API-Key header. The web interface asks for the key.

With --ui-actions the web interface can also run protocol actions such as testconnect or
listmail on this computer. The API key then gives access to much more than sending mail,
so this is off by default and needs a loopback --listen address.

By default (--queue=auto) a message that the mail server could not accept because of a
temporary problem is stored in a persistent queue, unencrypted, and delivered later; the
answer is then 202 with status "queued". With --queue=always every message is queued.
See 'gomailtest queue --help'.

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
				EnableUI:  v.GetBool("ui"),
				UIActions: v.GetBool("ui-actions"),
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
			if err := checkUI(cfg); !mcpStdio && err != nil {
				return err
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

			set, err := backends.Load(ctx, configPath, slogger, func(p backends.Problem) {
				if p.Backend == "jmap" { // no endpoint; only used to deliver queued messages
					if !p.Unset {
						slogger.Warn(p.Reason, "error", p.Err)
					}
					return
				}
				args := []any{}
				if p.Err != nil {
					args = append(args, "error", p.Err)
				}
				slogger.Warn(fmt.Sprintf("%s — POST /%s/sendmail will return 503", p.Reason, p.Backend), args...)
			})
			if err != nil {
				return err
			}

			srv := New(cfg, set.SMTP, set.Graph, set.GraphClient, set.EWS, set.Gmail, set.GmailService, slogger)
			mode, err := queue.ParseMode(v.GetString("queue"))
			if err != nil {
				return err
			}
			if mode != queue.ModeOff {
				stop, err := startQueue(ctx, v, mode, srv, set, mcpStdio, slogger)
				switch {
				case err == nil:
					// Runs after the server has stopped accepting messages.
					defer stop()
				case mode == queue.ModeAlways || errors.Is(err, errQueueSettings):
					return err
				default:
					slogger.Warn("The queue is not available; messages are only sent directly", "error", err)
					srv.QueueBroken()
				}
			}
			if mcpStdio {
				return srv.RunMCPStdio(ctx, os.Stdin, mcpStdout)
			}
			if cfg.EnableUI {
				ui, err := newUI(ctx, cmd.Root(), v, cfg, mode, slogger)
				if err != nil {
					return err
				}
				srv.UseUI(ui)
			}
			return srv.Run(ctx)
		},
	}

	cmd.Flags().Int("port", 8080, "HTTP listen port (env: SERVE_PORT)")
	cmd.Flags().String("listen", "127.0.0.1", "Bind address; use 0.0.0.0 to listen on all interfaces (env: SERVE_LISTEN)")
	cmd.Flags().String("api-key", "", "Required X-API-Key header value (env: SERVE_API_KEY)")
	cmd.Flags().Bool("mcp", true, "Mount the MCP (Streamable HTTP) endpoint at /mcp on the HTTP server (env: SERVE_MCP)")
	cmd.Flags().Bool("mcp-stdio", false, "Run as an MCP server over stdio instead of the HTTP server; no API key required (env: SERVE_MCP_STDIO)")

	cmd.Flags().Bool("ui", true, "Serve the web interface at /ui/ (env: SERVE_UI)")
	cmd.Flags().Bool("ui-actions", false, "Let the web interface run protocol actions such as testconnect and listmail; needs a loopback --listen address (env: SERVE_UI_ACTIONS)")

	queue.RegisterModeFlag(cmd, "SERVE_QUEUE")
	queue.RegisterMaxAgeFlag(cmd)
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
	_ = v.BindEnv("ui", "SERVE_UI")
	_ = v.BindEnv("ui-actions", "SERVE_UI_ACTIONS")

	return cmd
}

// errQueueSettings marks invalid settings, which are never ignored.
var errQueueSettings = errors.New("invalid queue settings")

// startQueue switches srv to the persistent queue and starts the delivery
// workers. The returned function stops them, letting sends in progress finish,
// and closes the queue.
func startQueue(ctx context.Context, v *viper.Viper, mode queue.Mode, srv *Server, set *backends.Set, stdio bool, slogger *slog.Logger) (stop func(), err error) {
	limit := v.GetInt("queue-max")
	maxAge := v.GetDuration("queue-max-age")
	if limit < 0 || maxAge < 0 || v.GetDuration("queue-retention") < 0 || v.GetInt("queue-workers") < 1 {
		return nil, fmt.Errorf("%w: --queue-max, --queue-max-age and --queue-retention must not be negative, --queue-workers must be at least 1", errQueueSettings)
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
	workers, err := queuecmd.NewWorkers(v, store, set, queuecmd.WorkerOptions{SkipUnusable: mode == queue.ModeAuto}, results, slogger)
	if err != nil {
		closeAll()
		return nil, err
	}
	workerCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	srv.UseQueue(QueueOptions{Mode: mode, Store: store, Limit: limit, MaxAge: maxAge,
		Serves: workers.Serves, Notify: workers.Notify, Context: workerCtx})
	done := make(chan struct{})
	go func() {
		defer close(done)
		workers.Run(workerCtx)
	}()
	return func() {
		cancel()
		<-done
		closeAll()
	}, nil
}
