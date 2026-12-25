# gomailtesttool

Portable CLI for testing email infrastructure: SMTP, IMAP, POP3, JMAP, and Microsoft EWS (on-prem) + Graph (Exchange Online). Single binary, no runtime dependencies, cross-platform (Windows, Linux, macOS).

**Repository:** [https://github.com/ehlo-pl/gomailtesttool](https://github.com/ehlo-pl/gomailtesttool)

## Note - see for some alternatives 

it's some testing tool, not always consiered on real production (but it could be useful), rather for testing if my happy path is fullfiled. I would be happy if you use it, but please at least look on some [alternatives for gomailtesttool](docs/ALTERNATIVES.md).

## Commands

```bash
gomailtest <protocol> <action> [flags]
```

| Protocol | Actions | Use case |
|----------|---------|----------|
| `smtp` | `testconnect`, `testauth`, `teststarttls`, `sendmail` | On-premises SMTP / Exchange relay |
| `imap` | `testconnect`, `testauth`, `teststarttls`, `listfolders`, `listmail`, `exportmessages`, `deletemessages` | IMAP mailbox access |
| `pop3` | `testconnect`, `testauth`, `teststarttls`, `listmail`, `exportmessages`, `deletemessages` | POP3 mailbox access |
| `jmap` | `testconnect`, `testauth`, `sendmail`, `listfolders`, `listmail`, `exportmessages`, `deletemessages` | JMAP (RFC 8620) servers |
| `ews` | `testconnect`, `testauth`, `sendmail`, `draft`, `listfolders`, `listmail`, `exportmessages`, `deletemessages`, `getevents`, `sendinvite`, `respondmeeting`, `getschedule`, `findtimeslot`, `freebusy`, `getfolder`, `autodiscover` | On-premises Exchange via EWS (Exchange 2007–2019) |
| `msgraph` | `testconnect`, `testauth`, `sendmail`, `draft`, `listfolders`, `listmail`, `exportmessages`, `removemessages`, `getevents`, `sendinvite`, `respondmeeting`, `getschedule`, `findtimeslot`, `exportbearertoken` | Exchange Online via Microsoft Graph API |
| `gmail` | `testconnect`, `testauth`, `sendmail`, `draft`, `listfolders`, `listmail`, `exportmessages`, `deletemessages`, `getevents`, `sendinvite`, `getschedule`, `findtimeslot`, `exportbearertoken` | Google Workspace / Gmail via the Gmail & Calendar APIs |

See tables below for the full action × protocol matrix, including deprecated aliases (`getinbox`, `exportinbox`, `searchandexport`, `getmailboxes`).

Run `gomailtest <protocol> --help` for flags and environment variables.
Quick reference for all CLI actions available across supported mail/calendar protocols. Actions shared by several protocols have their own page in [docs/actions/](docs/actions/README.md).

| Action              | SMTP | IMAP | POP3 | JMAP | EWS | msgraph | Gmail |
|---------------------|:----:|:----:|:----:|:----:|:---:|:-------:|:-----:|
| [`testconnect`](docs/actions/testconnect.md)       | ✓    | ✓    | ✓    | ✓    | ✓   | ✓       | ✓     |
| [`testauth`](docs/actions/testauth.md)          | ✓    | ✓    | ✓    | ✓    | ✓   | ✓       | ✓     |
| [`teststarttls`](docs/actions/teststarttls.md)      | ✓    | ✓    | ✓    | —    | —   | —       | —     |
| [`sendmail`](docs/actions/sendmail.md)          | ✓    | —    | —    | ✓    | ✓   | ✓       | ✓     |
| [`draft`](docs/actions/draft.md)             | —    | —    | —    | —    | ✓   | ✓       | ✓     |
| [`listfolders`](docs/actions/listfolders.md)       | —    | ✓    | —    | ✓    | ✓   | ✓       | ✓     |
| [`listmail`](docs/actions/listmail.md)          | —    | ✓    | ✓    | ✓    | ✓   | ✓       | ✓     |
| [`exportmessages`](docs/actions/exportmessages.md)    | —    | ✓    | ✓    | ✓    | ✓   | ✓       | ✓     |
| [`deletemessages`](docs/actions/deletemessages.md)    | —    | ✓    | ✓    | ✓    | ✓   | ✓       | ✓     |
| [`getevents`](docs/actions/getevents.md)         | —    | —    | —    | —    | ✓   | ✓       | ✓     |
| [`sendinvite`](docs/actions/sendinvite.md)        | —    | —    | —    | —    | ✓   | ✓       | ✓     |
| [`respondmeeting`](docs/actions/respondmeeting.md) | —    | —    | —    | —    | ✓   | ✓       | —     |
| [`getschedule`](docs/actions/getschedule.md)       | —    | —    | —    | —    | ✓   | ✓       | ✓     |
| [`findtimeslot`](docs/actions/findtimeslot.md)      | —    | —    | —    | —    | ✓   | ✓       | ✓     |
| `freebusy`          | —    | —    | —    | —    | ✓   | —       | —     |
| [`exportbearertoken`](docs/actions/exportbearertoken.md) | —    | —    | —    | —    | —   | ✓       | ✓     |
| `getfolder`         | —    | —    | —    | —    | ✓   | —       | —     |
| `autodiscover`      | —    | —    | —    | —    | ✓   | —       | —     |
| `getmailboxes`      | —    | —    | —    | A    | —   | —       | —     |
| `getinbox`          | —    | —    | —    | —    | —   | D       | D     |
| `exportinbox`       | —    | —    | —    | —    | —   | D       | —     |
| `searchandexport`   | —    | —    | —    | —    | —   | D       | A     |

On msgraph, `deletemessages` is an alias of `removemessages`.

Legend: ✓ implemented · A alias of a canonical action · D deprecated (still works)

## Aliases and deprecations

| Old invocation              | Canonical replacement                        | Notes |
|-----------------------------|----------------------------------------------|-------|
| `jmap getmailboxes`         | `jmap listfolders`                           | Cobra alias, identical behavior |
| `gmail searchandexport`     | `gmail exportmessages --search "..."`        | Cobra alias of exportmessages |
| `msgraph getinbox`          | `msgraph listmail --folder inbox`            | Deprecated; delegates to listmail |
| `gmail getinbox`            | `gmail listmail --label INBOX`               | Deprecated; delegates to listmail |
| `msgraph exportinbox`       | `msgraph exportmessages --folder inbox`      | Deprecated; note exportinbox writes JSON, exportmessages writes .eml |
| `msgraph searchandexport`   | `msgraph exportmessages --messageid "..."`   | Deprecated; note searchandexport writes JSON, exportmessages writes .eml |

Related flags: `msgraph exportmessages` accepts `--folder` (scope search / export newest N of a folder); `gmail exportmessages` accepts `--search` (raw Gmail query, overrides `--messageid`/`--subject`).

## findtimeslot

Searches a **specific other user's** calendar (`--to`, required) for free meeting slots. Busy data comes from the protocol's free/busy API (EWS GetUserAvailability, msgraph getSchedule, Gmail Calendar freeBusy) and free slots are computed client-side — identical semantics on every protocol, and it works with app-only authentication.

Defaults: 30-minute slots (`--duration`), window = now → +5 working days (`--start`/`--end`), first 3 slots (`--count`), constrained to working hours 08:00–17:00 UTC, Monday–Friday.

JMAP is not supported: JMAP (RFC 8620) has no availability/free-busy API, and the JMAP Calendars extension is still a draft without server support.

## sendmail default body

By default (`--body-source static`), `sendmail` (smtp, jmap, ews, msgraph, gmail) run without any body sends one of 20 built-in samples, picked at random, with the one-line placeholder text as the last line: filler text in 10 languages (Latin, Polish, German, French, Spanish, Italian, Portuguese, Ukrainian, Greek, Japanese), 5 made-up business mails and 5 made-up personal mails. When no subject is given, the sample sets it, for example `Lorem ipsum: Polish` or `Dinner on Saturday?`. The samples are plain text and no content site is contacted. Subjects and opening paragraphs avoid words such as "test" or "example". Instead these headers are added: `X-Testing: true <computer name>`, `Content-Language: <language tag>` (`X-Content-Language` with msgraph, EWS and JMAP) and `X-Content-Encoding: UTF-8`. With `--body-source wikipedia` (env `<PROTOCOL>BODYSOURCE`, config key `body-source`) the message is instead filled with a random featured article from English Wikipedia. "Without any body" means no `--body`, `--bodyhtml` or `--template`, whether set by flag, env var or config file.

- **Categories.** By default articles come from these FA-Class WikiProject categories: Computer science, Computing, Technology, Engineering, Systems, Internet, Telecommunications, Cryptography, Robotics, Statistics, Chemistry and Astronomy (about 230 articles). A category is picked at random, then an article within it. `--body-categories` (env `<PROTOCOL>BODYCATEGORIES`, config key `body-categories`) replaces the list with your own comma-separated categories; the `Category:` prefix is optional.
- **A new article on every run.** Before picking, the tool reads the action's default result logs (`_<tool>_sendmail_*.csv` and `.jsonl` in the temp directory, all dates). It skips every article whose title already appears in a logged subject. When every article in the categories has been used, one is repeated and a warning is logged. This only works while no subject is given, because the subject is where the title is recorded. With your own `--subject` the title is not logged, so repeats can happen.
- **Message content.** The message gets a plain-text and an HTML part, each with a source link and the CC BY-SA 4.0 attribution. When no subject is given, the subject is `Wikipedia: <article title>`, for example `Wikipedia: Caesar cipher`. A subject you set yourself (flag, env var or config file) is kept.
- **Fetch failures.** If the fetch fails, for example with no Internet access, a warning is logged and the one-line placeholder body is sent instead. The request uses `HTTP(S)_PROXY`, and with msgraph also `--proxy`.

With `--body-source rfc` the message is filled with a random RFC from the IETF's archive at [rfc-editor.org](https://www.rfc-editor.org) instead.

- **Selection.** Any RFC listed with a plain-text version can be picked. RFCs whose number already appears in a logged subject of the action are skipped. `--body-categories` is ignored.
- **Message content.** The full text goes into the plain-text part and, preformatted, into the HTML part, each with a source link and a copyright (BCP 78) note. Text over 1 MiB is cut, with a link to the rest. When no subject is given, the subject is `RFC <number>: <title>`, for example `RFC 5321: Simple Mail Transfer Protocol`.
- **Fetch failures** are handled as for Wikipedia: a warning, then the placeholder body. The 15 s timeout and proxy settings are the same.

With `--body-source poetry` the message is filled with a random public domain poem from [PoetryDB](https://poetrydb.org) (about 3,000 classic poems).

- **Selection.** Ten random poems are requested and the first one not already named in a logged subject of the action is used. If all ten were used, one is repeated and a warning is logged. `--body-categories` is ignored.
- **Message content.** The poem goes into the plain-text part and, preformatted, into the HTML part, with the PoetryDB CC BY 4.0 attribution. When no subject is given, the subject is `Poem: <title> by <author>`.
- **Fetch failures** are handled as for Wikipedia.

## freebusy (EWS only)

An EWS-only Free/Busy smoke test: queries `GetUserAvailability` for one or more mailboxes and returns a deterministic **PASS/FAIL** result with per-mailbox event counts and a status breakdown. Requires `--mailbox`, `--start`, and `--end`; additional mailboxes go in `--to` (comma-separated). Times are interpreted in `--timezone` (default UTC) and merged at `--interval` minutes (5–60, default 30). Useful for verifying a service account can read free/busy data and diagnosing permission errors (`ErrorCalendarNoFreeBusyAccess`). See [docs/protocols/ews.md](docs/protocols/ews.md#freebusy--freebusy-availability-test) for full documentation.

## Authentication methods

| Protocol  | Auth methods                                                                 |
|-----------|------------------------------------------------------------------------------|
| SMTP      | PLAIN, LOGIN, CRAM-MD5, XOAUTH2, NTLM, GSSAPI                               |
| IMAP      | PLAIN, LOGIN, XOAUTH2                                                        |
| POP3      | USER/PASS, APOP, XOAUTH2                                                     |
| JMAP      | Bearer token, Basic                                                          |
| EWS       | NTLM, Basic, Bearer (OAuth2)                                                 |
| msgraph   | Client secret, PFX certificate, Windows cert store thumbprint, bearer token, device code / browser (delegated) |
| Gmail     | Service account with domain-wide delegation, bearer token, interactive OAuth (loopback) |


## Quick Start

### Build

```powershell
# Build all tools
.\src\build-all.ps1

# Or build only the unified binary
go -C src build -o ../bin/gomailtest.exe ./cmd/gomailtest
```

See [BUILD.md](docs/BUILD.md) for cross-platform builds and individual binary instructions.

### SMTP

```powershell
# Test connectivity
gomailtest smtp testconnect --host smtp.example.com --port 25

# Comprehensive TLS diagnostics
gomailtest smtp teststarttls --host smtp.example.com --port 587

# Test authentication (auto-selects best method)
gomailtest smtp testauth --host smtp.example.com --port 587 \
  --username user@example.com --password "..."

# NTLM — on-premises Exchange / Windows SMTP
gomailtest smtp testauth --host exchange.contoso.com --port 25 \
  --username "CONTOSO\user" --password "..."

# GSSAPI/Kerberos — on-premises Exchange / Active Directory
gomailtest smtp testauth --host exchange.contoso.com --port 25 \
  --username "alice@CONTOSO.COM" --password "..." --authmethod GSSAPI

# XOAUTH2 — Microsoft 365 / Google Workspace
gomailtest smtp testauth --host smtp.office365.com --port 587 \
  --username user@company.com --accesstoken "eyJ..."

# OAUTHBEARER — RFC 7628 SASL OAuth (OAuth 2.0/2.1 tokens)
gomailtest smtp testauth --host smtp.example.com --port 587 \
  --username user@example.com --accesstoken "eyJ..." --authmethod OAUTHBEARER

# Send test email
gomailtest smtp sendmail --host smtp.example.com --port 587 \
  --username user@example.com --password "..." \
  --from sender@example.com --to recipient@example.com
```

See [docs/protocols/smtp.md](docs/protocols/smtp.md) for full documentation.

### IMAP

```powershell
gomailtest imap testconnect --host imap.gmail.com --imaps
gomailtest imap testauth --host imap.gmail.com --imaps \
  --username user@gmail.com --password "app-password"
gomailtest imap listfolders --host imap.gmail.com --imaps \
  --username user@gmail.com --password "app-password"
```

See [docs/protocols/imap.md](docs/protocols/imap.md) for full documentation.

### POP3

```powershell
gomailtest pop3 testconnect --host pop.example.com --port 995 --pop3s
gomailtest pop3 testauth --host pop.example.com --port 995 --pop3s \
  --username user@example.com --password "..."
```

See [docs/protocols/pop3.md](docs/protocols/pop3.md) for full documentation.

### JMAP

```powershell
gomailtest jmap testconnect --host jmap.fastmail.com
gomailtest jmap getmailboxes --host jmap.fastmail.com \
  --username user@fastmail.com --accesstoken "fmu1-..."
```

See [docs/protocols/jmap.md](docs/protocols/jmap.md) for full documentation.

### EWS (Exchange Web Services)

```powershell
gomailtest ews testconnect --host mail.example.com
gomailtest ews testauth --host mail.example.com \
  --username "DOMAIN\user" --password "..."
gomailtest ews getfolder --host mail.example.com \
  --username "DOMAIN\user" --password "..."
gomailtest ews autodiscover --host mail.example.com \
  --username user@example.com
```

See [docs/protocols/ews.md](docs/protocols/ews.md) for full documentation.

### Microsoft Graph (Exchange Online)

```powershell
$env:MSGRAPHTENANTID = "your-tenant-id"
$env:MSGRAPHCLIENTID = "your-client-id"
$env:MSGRAPHSECRET   = "your-secret"
$env:MSGRAPHMAILBOX  = "user@example.com"

# Diagnostics (no mailbox needed)
gomailtest msgraph testconnect                 # network/TLS reachability, no credentials
gomailtest msgraph testauth                     # verify the credential, show granted roles

gomailtest msgraph getevents
gomailtest msgraph sendmail --to "recipient@example.com"
gomailtest msgraph getinbox --count 10
```

See [docs/protocols/msgraph.md](docs/protocols/msgraph.md) for full documentation.

### Gmail (Google Workspace)

```powershell
# Service account with domain-wide delegation, impersonating a Workspace user
gomailtest gmail testauth   --credentials sa.json --mailbox user@corp.com
gomailtest gmail sendmail   --credentials sa.json --mailbox user@corp.com --to "recipient@corp.com"
gomailtest gmail getinbox   --credentials sa.json --mailbox user@corp.com --count 10
gomailtest gmail getevents  --credentials sa.json --mailbox user@corp.com --count 5
```

See [docs/protocols/gmail.md](docs/protocols/gmail.md) for full documentation.

## End-to-End Testing Loop

To validate a real delivery path, use `gomailtest` in three steps:

1. send through `smtp sendmail` or `msgraph sendmail`
2. collect the delivered message from Gmail with `gmail exportmessages --output json`
3. POST that JSON to your own dashboard or web page backend

See [docs/INTEGRATION_TESTS.md](docs/INTEGRATION_TESTS.md#end-to-end-loop-send-via-smtp-or-ms-graph-verify-with-gmail) for a complete example.

## SMTPS vs STARTTLS

| Method | Port | Flag | Description |
|--------|------|------|-------------|
| SMTPS | 465 | `--smtps` | Implicit TLS — encryption starts immediately |
| STARTTLS | 587/25 | `--starttls` | Explicit TLS — plain connection upgrades after STARTTLS |

| Provider | SMTPS (port 465) | STARTTLS (port 587) |
|----------|------------------|---------------------|
| Gmail | `smtp.gmail.com --smtps` | `smtp.gmail.com --port 587` |
| Microsoft 365 | Not supported | `smtp.office365.com --port 587` |
| Yahoo | `smtp.mail.yahoo.com --smtps` | `smtp.mail.yahoo.com --port 587` |

## Environment Variables

Each protocol uses a dedicated prefix:

| Protocol | Prefix | Example |
|----------|--------|---------|
| SMTP | `SMTP` | `SMTPHOST`, `SMTPPORT`, `SMTPPASSWORD` |
| IMAP | `IMAP` | `IMAPHOST`, `IMAPPORT`, `IMAPPASSWORD` |
| POP3 | `POP3` | `POP3HOST`, `POP3PORT`, `POP3PASSWORD` |
| JMAP | `JMAP` | `JMAPHOST`, `JMAPPORT`, `JMAPACCESSTOKEN` |
| EWS | `EWS` | `EWSHOST`, `EWSUSERNAME`, `EWSPASSWORD` |
| msgraph | `MSGRAPH` | `MSGRAPHTENANTID`, `MSGRAPHSECRET` |
| gmail | `GMAIL` | `GMAILCREDENTIALS`, `GMAILMAILBOX`, `GMAILBEARERTOKEN` |

## Documentation

### Rules for Applications Built on gomailtesttool

Companion applications such as `dmarcanalyzer` and `testmailflow` add workflows on top of the shared protocol code. Follow these rules when adding or extending an application:

1. **Keep application logic separate.** Place the application under `src/apps/<AppName>`, with a small `cmd/<binary>` entry point and application-specific `internal` packages for configuration, workflows, storage and reports. Use the repository's Go module in `src/`, not a separate `go.mod`. Go's `internal` import rules mean these shared packages are for applications in this repository, not a public SDK for external modules.
2. **Reuse protocol implementations.** Use `src/internal/common/fetch.Session` for mailbox access and `src/internal/common/send.Sender` for sending, backed by `src/internal/protocols`. Do not copy authentication, TLS or protocol code, or parse human-readable CLI output. Put reusable protocol capabilities in the shared layer and keep domain-specific processing in the application. External applications can instead invoke canonical `gomailtest` commands with a documented machine-readable output format, where supported.
3. **Follow the existing CLI and configuration conventions.** Use Cobra, Viper and the shared bootstrap, logger and version helpers. Give application settings their own YAML section and environment prefix (for example, `dmarc:` / `DMARC*` or `testmailflow:` / `TMF*`). Preserve protocol flag names and, when using protocol environment bindings, their existing prefixes. Apply precedence consistently: CLI flags > environment variables > configuration file > defaults. Validate configuration before starting work.
4. **Keep output automation-friendly.** Reserve stdout for requested results; send progress and diagnostics to stderr or the configured service log. Shared fetch/send implementations must stay quiet. Document output formats and exit codes, and distinguish operational failures from workflow results, such as a mailbox access failure versus a missing message.
5. **Respect protocol semantics and resource lifetimes.** Pass contexts through network and database operations, use bounded timeouts and retries, and close sessions, senders and stores on every exit path. Serialize access to each `send.Sender`. Treat message keys as protocol-specific and persist them with their mailbox/source identity; IMAP keys include UIDVALIDITY, while POP3 uses UIDL and commits deletions when the session closes.
6. **Make stateful work restart-safe and deletion opt-in.** Persist progress and deduplication keys so retries and restarts do not silently lose work or repeatedly process the same message. Delete only explicitly selected messages after successful processing, with documented confirmation and provider-specific behavior. Use read-only mailbox permissions unless deletion is enabled.
7. **Protect credentials and untrusted content.** Never commit real credentials or expose them in logs, reports or metrics. Protect configuration, message files and databases with owner-only permissions or Windows ACLs. Treat downloaded MIME, XML and archives as untrusted: bound parsing/decompression and escape content for each output format. Services must use non-interactive authentication; network endpoints need an explicit trust boundary and restricted exposure. Follow [SECURITY.md](.github/SECURITY.md).
8. **Preserve portable deployment.** Prefer a standalone, pure-Go binary without CGO or external runtime dependencies, as the existing applications do. Keep platform-specific service and logging code behind build tags, with appropriate implementations for other platforms. Store writable state in an application data directory, not the source tree or binary directory.
9. **Ship documentation, tests and build integration together.** Add an application README covering build commands, configuration, permissions, output, state and platform limitations, and link it here. Add focused tests using synthetic messages or fake fetch/send implementations; keep credential-dependent integration tests opt-in. Run affected tests and the repository's formatter/linter, and check supported platform builds. Register the binary in `Makefile`, `src/build-all.ps1` and `.github/workflows/build.yml`, including release packaging.

Use [DMARCanalyzer](src/apps/DMARCanalyzer/README.md) as a collection/reporting example and [TestMailFlow](src/apps/TestMailFlow/README.md) as a scheduled-service example.

### Protocol Docs
- [docs/actions/](docs/actions/README.md) — common actions compared across protocols
- [docs/queue.md](docs/queue.md) — persistent message queue for all `sendmail` commands
- [docs/protocols/smtp.md](docs/protocols/smtp.md) — SMTP tool
- [docs/protocols/imap.md](docs/protocols/imap.md) — IMAP tool
- [docs/protocols/pop3.md](docs/protocols/pop3.md) — POP3 tool
- [docs/protocols/jmap.md](docs/protocols/jmap.md) — JMAP tool
- [docs/protocols/ews.md](docs/protocols/ews.md) — EWS tool (on-premises Exchange)
- [docs/protocols/msgraph.md](docs/protocols/msgraph.md) — Microsoft Graph tool
- [docs/protocols/gmail.md](docs/protocols/gmail.md) — Gmail / Google Workspace tool
- [docs/protocols/serve.md](docs/protocols/serve.md) — HTTP serve mode (REST API with X-API-Key, MCP and a web interface)

### Companion Tools
- [src/apps/DMARCanalyzer/README.md](src/apps/DMARCanalyzer/README.md) — `dmarcanalyzer`: collect DMARC aggregate reports (Graph, Gmail, IMAP, POP3) as .eml, store them in SQLite and summarize by period (text, Markdown, CSV, JSON, HTML)
- [src/apps/TestMailFlow/README.md](src/apps/TestMailFlow/README.md) — `testmailflow`: mail flow probe service — send over SMTP / Graph / EWS, verify arrival over Graph, EWS, Gmail, IMAP or POP3; Windows service, Event Log, `/healthz` and `/metrics`
- [src/apps/HybridTest/README.md](src/apps/HybridTest/README.md) — `hybridtest`: on-demand client-side tests of an Exchange hybrid — Autodiscover redirect, logon, cross-premises mail flow (AuthAs, Junk), free/busy and meetings; JSON / JUnit / HTML reports

### General Docs
- [docs/config-file.md](docs/config-file.md) — `--config` YAML config file (defaults for any protocol/action)
- [BUILD.md](docs/BUILD.md) — Build instructions
- [docs/protocols/msgraph.md](docs/protocols/msgraph.md) — Microsoft Graph examples, CSV schemas, and tips
- [docs/TROUBLESHOOTING.md](docs/TROUBLESHOOTING.md) — Common errors and solutions
- [SECURITY.md](.github/SECURITY.md) — Security policy and threat model
- [RELEASE.md](docs/RELEASE.md) — Release process and versioning policy

## Security

The protocol commands are diagnostic CLI tools designed for authorized personnel (system administrators, IT staff). `serve` is an opt-in HTTP service with a separate trust boundary; it is intended only for controlled deployments with authorized callers, not as a public-facing API.

- CLI flags and environment variables are **trusted input** from authorized users
- CLI commands are **not designed** for untrusted web/API input; `serve` requires network restrictions and protected transport for remote access
- Defense-in-depth measures: CRLF sanitization, password masking in logs
- See [SECURITY.md](.github/SECURITY.md#serve-mode-trust-boundary) for the complete threat model and serve deployment requirements

## License

Provided as-is for testing and automation purposes.

                          ..ooOO END OOoo..
