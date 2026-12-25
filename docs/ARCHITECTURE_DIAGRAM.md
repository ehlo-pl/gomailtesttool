# Architecture Diagram - gomailtesttool Suite

## Overview

**gomailtesttool** is a suite for testing email infrastructure. It consists of:

- **`gomailtest`**, a unified CLI with 7 protocol subcommands, an HTTP/MCP server, a persistent message queue and developer tooling
- **four applications** in `src/apps/`, built on the same protocol packages

All Go code is in `src/`, which is the root of the Go module. Package paths in this document, such as `internal/queue`, are relative to it.

Seven binaries are released per platform:

| Binary | Contents |
|--------|----------|
| `gomailtest` | smtp, imap, pop3, jmap |
| `gomailtest-exchange` | ews, msgraph |
| `gomailtest-gmail` | gmail |
| `dmarcanalyzer` | collects DMARC aggregate reports and summarizes them |
| `testmailflow` | mail flow probe service |
| `warmingup` | domain warm-up service |
| `hybridtest` | Exchange hybrid test suite |

The three `gomailtest` binaries are the same program with different protocol subcommands, selected by build tags. `serve`, `queue` and `devtools` are in all three. `go build` without tags includes every protocol.

Subcommands of `gomailtest`:

- **smtp** - SMTP connectivity, TLS diagnostics, authentication, sending
- **imap** - IMAP server testing with OAuth2
- **pop3** - POP3 server testing with OAuth2
- **jmap** - JMAP protocol testing
- **ews** - Exchange Web Services (on-premises Exchange)
- **msgraph** - Microsoft Graph API (Exchange Online)
- **gmail** - Google Workspace / Gmail API
- **serve** - HTTP/REST and MCP server that sends mail
- **queue** - delivers and manages queued messages
- **devtools** - release automation and environment variables

## Package Layers

Imports go downwards only.

```
cmd/gomailtest                             apps/<app>/cmd → apps/<app>/internal/cli
      │                                                 │
      ├─► internal/serve ──► internal/queuecmd          │
      │         │                   │                   │
      │         └───────┬───────────┘                   │
      │                 ▼                               │
      │         internal/backends                       │
      │                 │                               │
      ▼                 ▼                               ▼
internal/protocols/{smtp,imap,pop3,jmap,ews,msgraph,gmail}
      │                              │
      │                              ▼
      │                      internal/queue      (sending protocols only)
      ▼                              │
internal/{smtp,imap,pop3,jmap}/...   │
      │                              │
      ▼                              ▼
internal/common/*
```

- `internal/queue` knows no protocol. The protocol packages turn a message into a `queue.Message` and provide a `send.Sender` that delivers it.
- `internal/backends` loads the credentials of the unattended commands, `serve` and `queue run`.
- The apps use the neutral interfaces `fetch.Session`, `send.Sender` and `mailbox.Session` from `internal/common`, implemented by the protocol packages.

## File Structure

Tests are omitted; the main files of each package are listed.

```
gomailtesttool/
├── src/                              # Go module root (go.mod, go.sum)
│   ├── cmd/gomailtest/               # CLI entry point
│   │   ├── main.go                   # Execute(), error report, exit codes (1 = error, 75 = queued)
│   │   ├── root.go                   # Root command, --config, --quiet/--oneline setup
│   │   ├── oneline.go                # --oneline handling at the top level
│   │   └── protocols_<protocol>.go   # One per protocol; //go:build <protocol> || !custom
│   │
│   ├── apps/                         # Applications, each with cmd/ and internal/
│   │   ├── DMARCanalyzer/            # cli, config, dmarc, extract, pipeline, report, store
│   │   ├── TestMailFlow/             # cli, config, engine, eventlog, httpd, report, store
│   │   ├── warmingup/                # cli, config, content, engine, inspect, msoauth, schedule,
│   │   │                             # store, winacl; deploy/
│   │   └── HybridTest/               # backend, cli, config, report, suite
│   │
│   ├── internal/
│   │   ├── common/                   # Shared packages, see "Shared Internal Packages"
│   │   │
│   │   ├── queue/                    # Persistent queue in SQLite
│   │   │   ├── schema.sql, schema_v2.sql # Schema and its migration
│   │   │   ├── store.go              # Enqueue, Claim, MarkSent, Retry, Fail, Expire, Purge
│   │   │   ├── route.go              # Paused routes, worker activity
│   │   │   ├── worker.go             # Worker pool for one route
│   │   │   ├── mode.go               # --queue=auto|always|off and the shared flags
│   │   │   └── cli.go                # sendmail side: Submit, SendOrQueue, exit code 75
│   │   │
│   │   ├── queuecmd/                 # 'gomailtest queue' and the worker setup shared with serve
│   │   │   ├── cmd.go
│   │   │   └── worker.go
│   │   │
│   │   ├── backends/
│   │   │   └── backends.go           # Loads SMTP, Graph, EWS, Gmail and JMAP settings
│   │   │
│   │   ├── serve/                    # HTTP + MCP server
│   │   │   ├── cmd.go                # Flags, startup, queue workers
│   │   │   ├── config.go             # Config (Port, Listen, APIKey, EnableMCP)
│   │   │   ├── server.go             # Routes, API key middleware, /health, summary
│   │   │   ├── send.go               # Validation and direct sending, per backend
│   │   │   ├── queue.go              # Send or queue, idempotency keys, /queue
│   │   │   ├── {smtp,msgraph,ews,gmail}_handler.go   # POST /<backend>/sendmail
│   │   │   ├── ui.go                 # Settings for the web interface
│   │   │   └── mcp.go                # MCP tools, stdio transport
│   │   │
│   │   ├── webui/                    # Web interface of serve
│   │   │   ├── webui.go              # Static pages and routes
│   │   │   ├── catalogue.go          # Offered actions and options, from the command tree
│   │   │   ├── run.go                # Runs an action as a child process, streams its output
│   │   │   └── static/               # HTML, CSS and JavaScript, embedded in the binary
│   │   │
│   │   ├── protocols/                # Protocol implementations
│   │   │   │                         # All: cmd.go, config.go, testconnect.go
│   │   │   │                         # Sending: defaultbody.go; queue.go (smtp: enqueue.go)
│   │   │   ├── smtp/
│   │   │   │   ├── smtp_client.go    # Client, authentication mechanisms
│   │   │   │   ├── sendmail.go       # sendmail action, message building, --use-mx
│   │   │   │   ├── sendraw.go        # send.Sender, one connection per message
│   │   │   │   ├── session.go        # send.Sender that reuses its connection (queue workers)
│   │   │   │   ├── enqueue.go        # Builds queued messages
│   │   │   │   ├── teststarttls.go, testauth.go
│   │   │   │   └── tls_display.go
│   │   │   ├── imap/
│   │   │   │   ├── imap_client.go, xoauth2.go
│   │   │   │   ├── teststarttls.go, testauth.go, listfolders.go, listmail.go
│   │   │   │   ├── exportmessages.go # exportmessages and deletemessages
│   │   │   │   └── fetchraw.go, mailbox.go
│   │   │   ├── pop3/
│   │   │   │   ├── pop3_client.go
│   │   │   │   ├── teststarttls.go, testauth.go, listmail.go
│   │   │   │   ├── exportmessages.go # exportmessages and deletemessages
│   │   │   │   └── fetchraw.go
│   │   │   ├── jmap/
│   │   │   │   ├── jmap_client.go
│   │   │   │   ├── testauth.go, listfolders.go, listmail.go, sendmail.go
│   │   │   │   ├── exportmessages.go # exportmessages and deletemessages
│   │   │   │   └── mailbox.go
│   │   │   ├── ews/
│   │   │   │   ├── ews_client.go     # HTTP/SOAP client: NTLM, Basic, Bearer
│   │   │   │   ├── soap_bodies.go    # SOAP request bodies
│   │   │   │   ├── testauth.go, autodiscover.go, getfolder.go, listfolders.go, listmail.go
│   │   │   │   ├── sendmail.go       # sendmail and draft
│   │   │   │   ├── sendinvite.go, respondmeeting.go, getevents.go
│   │   │   │   ├── getschedule.go, findtimeslot.go, freebusy.go
│   │   │   │   ├── exportmessages.go # exportmessages and deletemessages
│   │   │   │   ├── fetchraw.go, sendraw.go, rawapi.go
│   │   │   │   └── autodiscover_api.go, availability.go, calendar.go, meetings_api.go   # API for apps
│   │   │   ├── msgraph/
│   │   │   │   ├── auth.go           # Credentials, Graph client
│   │   │   │   ├── handlers.go       # Most actions
│   │   │   │   ├── handlers_respondmeeting.go, testauth.go
│   │   │   │   ├── fetchraw.go, sendraw.go
│   │   │   │   ├── calendarapi.go, calendarapi_meetings.go   # API for apps
│   │   │   │   ├── cert_windows.go   # Windows certificate store
│   │   │   │   └── cert_stub.go      # Other platforms
│   │   │   └── gmail/
│   │   │       ├── auth.go           # Service account, bearer token, OAuth loopback
│   │   │       ├── handlers.go       # Most actions
│   │   │       └── fetchraw.go
│   │   │
│   │   ├── smtp/exchange/            # Exchange server detection
│   │   ├── smtp/protocol/            # Capabilities, commands, responses
│   │   ├── imap/protocol/            # Capabilities
│   │   ├── pop3/protocol/            # Capabilities, commands, responses
│   │   ├── jmap/protocol/            # Methods, session, types
│   │   │
│   │   └── devtools/                 # Developer subcommands
│   │       ├── env/                  # MSGRAPH* variables
│   │       └── release/              # Release automation
│   │
│   └── tests/integration/            # MS Graph integration tests (tag: integration)
│
├── scripts/check-integration-env.sh  # Checks MSGRAPH* before the integration tests
├── docs/                             # User and developer documentation
│   ├── actions/                      # One guide per action
│   ├── protocols/                    # One guide per protocol, and serve
│   ├── queue.md                      # Message queue
│   ├── config-examples/, env-examples/
│   ├── config-file.md, BUILD.md, RELEASE.md, TOOLS.md, ...
│   ├── docker/                       # Runs 'gomailtest serve' in a container
│   │   ├── Dockerfile
│   │   ├── docker-compose.serve-smtp.yml     # serve with SMTP, queue on a volume
│   │   ├── docker-compose.msgraph.yml        # Adds Microsoft Graph
│   │   └── .env.example              # Settings; copy to .env
│   ├── ChangeLog/                    # One file per version
│   ├── migration/                    # Plans of past changes
│   └── cr-results/                   # Past code reviews
├── Makefile                          # Primary build system
└── build-all.ps1                     # Windows build script
```

## Command Structure

| Action | smtp | imap | pop3 | jmap | ews | msgraph | gmail |
|--------|:----:|:----:|:----:|:----:|:---:|:-------:|:-----:|
| testconnect | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| teststarttls | ✓ | ✓ | ✓ | | | | |
| testauth | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| sendmail | ✓ | | | ✓ | ✓ | ✓ | ✓ |
| draft | | | | | ✓ | ✓ | ✓ |
| listfolders | | ✓ | | ✓ | ✓ | ✓ | ✓ |
| listmail | | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| exportmessages | | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| deletemessages | | ✓ | ✓ | ✓ | ✓ | ✓ ¹ | ✓ |
| getevents | | | | | ✓ | ✓ | ✓ |
| sendinvite | | | | | ✓ | ✓ | ✓ |
| respondmeeting | | | | | ✓ | ✓ | |
| getschedule | | | | | ✓ | ✓ | ✓ |
| findtimeslot | | | | | ✓ | ✓ | ✓ |
| exportbearertoken | | | | | | ✓ | ✓ |
| autodiscover, freebusy, getfolder | | | | | ✓ | | |

¹ Named `removemessages`; `deletemessages` is an alias.

Deprecated, still working: `getinbox` (msgraph, gmail), `exportinbox` and `searchandexport` (msgraph).

```
gomailtest
├── <protocol> <action>
├── serve
├── queue
│   ├── run        deliver queued messages
│   ├── list
│   ├── show
│   ├── retry
│   └── purge
└── devtools
    ├── env        check, show, clear
    └── release
```

## Build System

### Makefile (primary)

```
make build              → bin/gomailtest, all protocols
make build-custom PROTOCOLS="smtp imap"
                        → subset binary
make build-smtp-only | build-msgraph-only | build-standard-only
make build-dmarc | build-tmf | build-warmup | build-hybrid
                        → one application
make build-all          → gomailtest and all four applications
make test               → go -C src test ./...
make integration-test   → build, check environment, MS Graph integration tests
```

`build-all.ps1` does the same on Windows: `-Protocols "smtp imap"`, `-Dmarc`, `-MailFlow`, `-Warmup`, `-Hybrid`.

### Build tags

The `custom` tag switches the protocols off, and one tag per protocol switches it on again: `smtp`, `imap`, `pop3`, `jmap`, `ews`, `msgraph`, `gmail`. The tags select only the protocol subcommands: `serve` and `queue` can send through every backend in every binary.

### GitHub Actions (.github/workflows/build.yml)

```
Pull request, push to main:
  validate (windows)   build all 7 binaries, test the apps, the protocols and the
                       send and probe packages, collect coverage
  upload-coverage-go

Pull request, tag v*:
  lint (ubuntu)        golangci-lint; does not block

Tag v*:
  build                windows/amd64, linux/amd64, macos/arm64
                       → gomailtesttool-{os}-{arch}-{tag}.zip
                         (7 binaries, README.md, LICENSE)
  release              GitHub release with the three ZIP files
```

`claude-code-review.yml` is a separate workflow.

## Application Flow

```
gomailtest <protocol> <action> [flags]
          │
          ▼
cmd/gomailtest/root.go                     --quiet / --oneline, signal context
          │
          ▼
internal/protocols/<protocol>/cmd.go       settings: flag > environment > config file
          │                                validation, loggers
          ▼
<action>.go or handlers.go                 the operation
          │
          ├─► internal/common/{retry,ratelimit,network,tls,...}
          ├─► internal/<protocol>/protocol/
          └─► internal/common/logger       CSV or JSON result row
          │
          ▼
cmd/gomailtest/main.go                     error report, --oneline line, exit code
```

## Data Flow Example: Send Email via msgraph

```
gomailtest msgraph sendmail --mailbox user@example.com --to dest@example.com --subject "Test"
          │
          ▼
msgraph/cmd.go            validate, resolve --template, default body and recipient
          │
          ├── --queue=always ──► enqueueMail(): store the message, exit 0; no login
          ▼
msgraph/auth.go           NewGraphServiceClient()
          │
          ├── --queue=off ─────► SendEmail()
          ▼
queue.SendOrQueue()       --queue=auto (default)
          │
          ├── msgraph/queue.go      BuildQueued(): request body for POST /users/{mailbox}/sendMail
          ├── msgraph/handlers.go   SendEmail()
          │
          ├── accepted ──────────────────────────► exit 0
          ├── certainly not accepted, problem passes ► stored in the queue, exit 75
          └── any other error ───────────────────► exit 1
```

A direct send and a queue worker submit the same stored request.

## Message Queue

`internal/queue` stores messages in one SQLite database (`modernc.org/sqlite`, no CGO), which several processes can share. The user guide is [queue.md](queue.md).

```
sendmail (smtp, msgraph, ews, gmail, jmap)     serve: REST and MCP
          │                                          │
          │   --queue=auto     send at once; store only after a temporary refusal
          │   --queue=always   store
          ▼                                          ▼
┌───────────────────────── queue.db ─────────────────────────┐
│ messages        queued → sending → sent | failed           │
│ paused_routes   servers that refuse messages at the moment │
│ workers         when a worker last served a route          │
└────────────────────────────────────────────────────────────┘
          ▲
          │  Claim (lease), MarkSent / Retry / Release / Fail
          │
queue.Pool, one per configured backend, in 'serve' or 'queue run'
          │
          ▼
send.Sender of the protocol package ──► mail server or API
```

- **Route:** each message records its server or account, for example `user@host:port` or `msgraph:mailbox`. A worker claims only messages of its own route.
- **Claims:** a claim is a 6-minute lease with an owner token. If a worker dies, another one takes the message over. Delivery is therefore *at least once*.
- **Failures:** the protocol package classifies each error as a `send.Verdict`:

| Disposition | Direct send (`auto`) | Worker |
|-------------|----------------------|--------|
| `Permanent` | error | message fails |
| `Temporary` (outcome unknown) | error | message waits, 1 to 64 minutes |
| `Deferred` | queued | message waits, 1 to 64 minutes |
| `Overloaded` | queued | route pauses, 1 to 16 minutes |
| `Unreachable` | queued | route pauses, 1 second to 17 minutes |
| `Setup` (TLS, unknown host, configuration) | error | route pauses, 1 second to 17 minutes |
| `Refused` (login or access) | error | route pauses, 15 to 60 minutes |

- **After a pause,** one worker tries one message. The pause applies to all processes that use the database.
- **Durability:** WAL mode. Storing a message is synced to disk before it is confirmed; the other updates are not, so a power failure can repeat a delivery but not lose a message.
- **Privacy:** no credentials are stored. Messages are stored unencrypted, and their content is removed once they are sent.

## Protocol Implementations

### Authentication

| Protocol | Methods |
|----------|---------|
| smtp | PLAIN, LOGIN, CRAM-MD5, NTLM, GSSAPI, XOAUTH2, OAUTHBEARER |
| imap | PLAIN, LOGIN, XOAUTH2 |
| pop3 | USER/PASS, APOP, XOAUTH2 |
| jmap | Basic, Bearer |
| ews | NTLM, Basic, Bearer |
| msgraph | see below |
| gmail | see below |

EWS chooses the method itself: Bearer if `--accesstoken` is given, NTLM if the user name contains `\` or `--domain` is set, otherwise Basic.

### msgraph

```
auth.go → NewGraphServiceClient() → getCredential()
  ├─► Client secret               (--secret)
  ├─► Certificate, PFX file       (--pfx, --pfxpass)
  ├─► Certificate, Windows store  (--thumbprint) → cert_windows.go
  ├─► Bearer token                (--bearertoken)
  └─► Delegated sign-in           (--delegated, --authflow devicecode|browser)

handlers.go
  ├─► Mail:     SendEmail, SaveDraft, listMailFolders, listMailInFolder,
  │             exportMessages, removeMessages
  └─► Calendar: listEvents, createInvite, getSchedule, findTimeSlot
handlers_respondmeeting.go → respondMeeting
```

Throttling and temporary errors (HTTP 429, 503, 504) are retried, with the server's `Retry-After`, up to 5 minutes. `serve` and the queue workers leave this to the queue.

### gmail

```
auth.go → newTokenSource()
  ├─► Service account with domain-wide delegation  (--credentials, --mailbox)
  ├─► Bearer token                                 (--bearertoken)
  └─► Loopback OAuth2 sign-in                      (--oauth)

handlers.go
  ├─► Mail:     SendEmail, SaveDraft, listLabels, listMailByLabel,
  │             exportMessages, deleteMessages (moves to Trash)
  └─► Calendar: listEvents, createInvite, getSchedule, findTimeSlot
```

### Windows certificate store

```
cert_windows.go (build: windows)
  exportCertFromStore(thumbprint)
    ├─► find the certificate by its SHA-1 thumbprint
    ├─► copy it to an in-memory store
    ├─► PFXExportCertStoreEx() with a random password → memory only, no temporary file
    └─► auth.go builds the credential from the PFX data

cert_stub.go (build: !windows) → returns an error
```

## Serve Mode

```
gomailtest serve
  ├── Startup
  │   ├── API key required (--api-key / SERVE_API_KEY), except with --mcp-stdio
  │   ├── backends.Load(): SMTP*, MSGRAPH*, EWS*, GMAIL*, JMAP* or --config
  │   │   └── backend not configured → its endpoint returns 503, the others work
  │   └── unless --queue=off: open the queue, start the workers
  │
  ├── HTTP
  │   ├── GET  /                  endpoint summary, no API key
  │   ├── GET  /health            version and queue state, no API key
  │   ├── POST /smtp/sendmail     ┐
  │   ├── POST /msgraph/sendmail  │ 200 sent, 202 queued
  │   ├── POST /ews/sendmail      │
  │   ├── POST /gmail/sendmail    ┘
  │   ├── GET  /queue             totals, paused routes, last failures
  │   ├── GET  /queue/{id}        state of one message
  │   ├── POST, GET, DELETE /mcp  MCP over Streamable HTTP (disable with --mcp=false)
  │   ├── GET  /ui/               web interface, static files, no API key (disable with --ui=false)
  │   ├── GET  /ui/api/actions    actions and options that can be run
  │   └── POST /ui/api/run        run one, output as JSON lines; only with --ui-actions
  │
  └── MCP tools (HTTP, or stdio with --mcp-stdio)
      ├── smtp_sendmail, msgraph_sendmail, ews_sendmail, gmail_sendmail
      ├── queue_status            unless the queue is off
      └── list_backends
```

REST and MCP requests share one path:

```
<backend>_handler.go / mcp.go
          │
          ▼
queue.go  deliver()        queue mode, paused routes, Idempotency-Key
          │
          ├─► send.go      prepare<Backend>() and send<Backend>() → protocol package
          └─► queue.Store  stored messages → workers
```

- Requests carry only message content, never credentials.
- JMAP has no endpoint, but the workers deliver JMAP messages queued on the command line.
- The web interface starts `gomailtest <protocol> <action>` as a child process. Secrets go into its environment, other options into its arguments.
- In stdio mode no HTTP server is started. Standard output carries only the MCP protocol.

## Applications

| App | Reads mail over | Sends over | Storage |
|-----|-----------------|------------|---------|
| [DMARCanalyzer](../src/apps/DMARCanalyzer/README.md) | Graph, EWS, Gmail, IMAP, POP3 | - | SQLite |
| [TestMailFlow](../src/apps/TestMailFlow/README.md) | Graph, EWS, Gmail, IMAP, POP3 | SMTP, Graph, EWS | SQLite |
| [warmingup](../src/apps/warmingup/README.md) | IMAP, POP3, JMAP | SMTP | SQLite |
| [HybridTest](../src/apps/HybridTest/README.md) | EWS, Graph, Gmail, IMAP, POP3 | EWS, Graph, SMTP | - |

TestMailFlow and warmingup can run as Windows services (`internal/common/svc`). They keep their own databases and do not use the message queue.

## Shared Internal Packages

```
internal/common/
  ├── bootstrap/     signal context, config file, logger setup
  ├── email/         attachments, custom headers
  ├── endpoint/      named connections for the apps, ${ENV} expansion
  ├── errclass/      recognizes login, access, network and TLS errors
  ├── eventlog/      Windows Event Log; no-op elsewhere
  ├── export/        export directories and file names
  ├── fetch/         interface: read raw messages from a mailbox
  ├── logger/        CSV and JSON result logs, slog
  ├── mailbox/       interface: find a message in inbox or junk and act on it
  ├── mime/          builds messages, generates Message-IDs
  ├── network/       connections, also through a proxy; IPv4/IPv6 selection, MX lookup
  ├── oneline/       --oneline mode
  ├── probe/         probe messages of testmailflow and hybridtest
  ├── quiet/         --quiet mode
  ├── ratelimit/     token bucket
  ├── retry/         exponential backoff (up to 30 s), Retry-After (up to 5 min)
  ├── security/      masks credentials
  ├── send/          interface: submit a raw message; classifies failures
  ├── svc/           Windows service
  ├── template/      --template and --template-vars
  ├── timeslot/      free meeting slots
  ├── tls/           certificate display and checks
  ├── validation/    addresses, GUIDs, times, proxy URLs, paths
  ├── version/       the version number of the suite
  └── wikicontent/   default message content from Wikipedia, RFCs and poems
```

## devtools

```
gomailtest devtools env
  ├── check    are all required MSGRAPH* variables set?
  ├── show     values, secrets masked
  └── clear    prints the commands that unset them

gomailtest devtools release   (interactive, 13 steps)
  git status → secret scan → version → changelog → commit → push → tag
  → optional pull request → optional CI status → next development version
```

The release itself is built by GitHub Actions when the tag is pushed.

## Tests

- **Unit tests** are next to the code: `go -C src test ./...`. Protocol tests run against fake servers in the test process. See [UNIT_TESTS.md](UNIT_TESTS.md).
- **Integration tests** in `src/tests/integration/` send through Microsoft Graph and need the `MSGRAPH*` variables: `make integration-test`. See [INTEGRATION_TESTS.md](INTEGRATION_TESTS.md).

## Output Files

Result logs, in the temporary directory (`.jsonl` with `--logformat json`):

```
_{tool}_{action}_{date}.csv

  _smtptool_sendmail_2026-12-23.csv        one per protocol and action: smtptool, imaptool,
                                           pop3tool, jmaptool, ewstool, msgraphtool, gmailtool
  _servetool_smtp-sendmail_2026-12-23.csv  direct sends of serve, per backend
  _servetool_queue_2026-12-23.csv          deliveries by queue workers
```

Exported messages are written as `.eml` files to `export/{date}/`, in the temporary directory by default. The deprecated `exportinbox` and `searchandexport` write JSON.

## Architecture Evolution

- **v1.x:** single msgraphtool binary
- **v2.0:** several binaries with shared packages
- **v3.0:** one `gomailtest` binary with subcommands; `devtools` replaces the release scripts
- **v3.3:** `ews`, `serve`
- **v3.5:** MCP in `serve`
- **v3.6:** more actions for all protocols
- **v4.0:** `gmail`; build tags split the release into three `gomailtest` binaries
- **v4.x:** applications in `src/apps/`
- **v4.3.18:** `--oneline`
- **v4.3.19:** message queue; `queue` subcommand

The current version is in `src/internal/common/version/version.go`.

                          ..ooOO END OOoo..
