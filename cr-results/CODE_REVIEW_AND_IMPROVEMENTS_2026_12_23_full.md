# Code Review Results - gomailtesttool (whole codebase, two axes)

**Date:** 2026-12-23 | **Version:** 4.3.19 | **Commit:** 44354b8

Made with the `code-review` skill from `mattpocock/skills`. The fixed point is the empty repository, so every file counts as changed. Eight reviewers read four areas, each once per axis:

- **Standards:** does the code follow the documented rules? The repo has no coding standards file, so the rules come from `SECURITY.md`, the linter settings and package comments, plus the skill's list of code smells.
- **Spec:** does the code do what the documentation, changelogs and migration plans say?

The two axes are separate on purpose, so some problems appear in both. Each axis has 47 findings.

## How far the findings are verified

"CONFIRMED" in the reports means that the reviewer traced the code. The findings below were checked a second time; all of them hold. The others were not.

| Checked by | Finding | Reports |
|------------|---------|---------|
| Running it | An invalid `--logformat` crashes `testconnect` of smtp, imap, pop3 and ews | Standards 2.1, 3.1; Spec 3.10 |
| Running it | `--header` with a line break in the name adds a separate `Bcc:` header | Standards 1.2 |
| Running it | The error for a malformed proxy URL contains its password | Standards 1.4 |
| Running it | SMTP `testauth` reports success for a rejected XOAUTH2 token; POP3 does the same | Spec 2.1 |
| Reading | SMTP GSSAPI stops before the exchange is complete | Spec 2.2 |
| Reading | `serve` takes message settings from `SMTP*` and `MSGRAPH*` variables | Standards 1.1; Spec 1.1 |
| Reading | Gmail `--subject` can contain search operators | Spec 3.3 |
| Reading | Exported files overwrite each other (msgraph, imap) | Spec 2.4, 3.4 |
| Reading | EWS `--mailbox` does not impersonate | Spec 3.1 |
| Reading | Graph `findtimeslot` ignores the error for a recipient | Spec 3.2 |
| Reading | Exit code 0 after failures: gmail and imap `deletemessages`, msgraph `sendinvite` | Standards 2.2, 3.2, 3.3; Spec 2.3, 3.5 |
| Reading | A POP3 message cut off by a lost connection counts as complete | Spec 2.6 |
| Reading | `--proxy` is not used by smtp, imap and pop3 | Standards 2.9; Spec 2.8 |
| Reading | `auto` does not queue after a connection lost before the transfer, or if the HTTP proxy is unreachable | Spec 1.2, 1.3 |
| Reading | Stopping a worker during a trial lengthens the pause | Spec 1.9 |
| Reading | `devtools release` takes the end of its input as "yes" | Spec 1.7 |
| Reading | dmarcanalyzer: saved messages overwrite each other; `--max` skips mail for good | Spec 4.1, 4.2 |
| Reading | warmingup: `address:` of a target is also used as the server to connect to | Standards 4.1 |

The numbers are report and finding, for example "Spec 2.1" is finding 1 of Spec report 2.

## Status

All findings in the table are fixed in the working tree, except **Spec 3.1** (EWS `--mailbox`), which needs a decision: add impersonation, or correct the documentation. The same fixes were made for the other protocols with the same fault. Also fixed: Standards 2.5 (JMAP file names) and 2.6 in Spec 2 (POP3), Spec 1.4 (`SMTPRATELIMIT`).

The findings outside the table are open.

## Standards

### Standards 1: Core, queue, serve, devtools

12 findings: 9 documented-rule breaches, 3 judgement calls. Nothing in the repo was changed. No tests or builds were run, only `go list` and a throwaway `url.Parse` check in the scratchpad.

#### Documented-rule breaches

1. **[CONFIRMED] internal/serve/send.go:111 and :178 - content env vars on the server leak into every SMTP and Graph API message.**
   - Rule: the comment at send.go:234-237 says "Content-bearing base fields are cleared so a server-side EWSTEMPLATE/EWSATTACHMENTS/EWSMESSAGEID cannot leak into every message sent through the API". `prepareEWS` and `prepareGmail` do this. `prepareSMTP` clears nothing, and `prepareMsgraph` clears only `AttachmentFiles`.
   - Input -> result:
     - `SMTPMESSAGEID=x@y`: every API mail has the same Message-ID.
     - `SMTPBODYHTML`, `SMTPATTACHMENTS` or `SMTPHEADER`: added to every mail.
     - `MSGRAPHMIMEBASE64=file.eml`: `msgraph.BuildQueued` ignores the request and sends that file, to the file's own recipients, each time.
   - Fix: clear these fields in both functions, ideally by overlaying request content on a connection-only copy.

2. **[CONFIRMED] internal/common/email/email.go:105-118 - custom header names are not stripped of CR/LF.**
   - Rule: the `ParseHeaders` comment promises "defense-in-depth against header injection" and an error for protected headers. SECURITY.md lists CRLF injection prevention for email headers. Only the value is sanitized, and mime.go:152 writes `h.Name` raw.
   - Input -> result: `--header $'X-A\r\nBcc: v@example.com'` gives the name `X-A\r\nBcc`. It passes the protected-header check, and `Build` emits a separate `Bcc:` line.
   - Fix: accept only RFC 5322 field-name characters in names.

3. **[CONFIRMED] internal/common/endpoint/endpoint.go:92-119 - `MaskedSettings` prints proxy passwords in clear.**
   - Rule: SECURITY.md, "Full credentials are never displayed". `ValidateProxyURL` explicitly supports `http://username:password@proxy...`, but `proxy` is not in `secretKeys`.
   - Input -> result: `proxy: http://u:secret@p:8080` is shown in full by `testmailflow validate` and `hybridtest validate`.
   - Fix: redact URL userinfo for `proxy`.

4. **[CONFIRMED] internal/common/validation/validation.go:233-235 - a malformed proxy URL puts its password in the error text.**
   - Rule: SECURITY.md, "Prevents password exposure in structured logs and error output". The `url.Parse` error is wrapped with `%w` and contains the raw URL.
   - Input -> result: `http://user:p%zz@proxy:8080` gives `parse "http://user:p%zz@proxy:8080": invalid URL escape`. SMTP, IMAP, POP3 and EWS validation call this.
   - Fix: return only the inner `url.Error.Err`.

5. **[CONFIRMED] internal/common/security/masking.go:52 - `MaskSecret` reveals most of a short secret, and endpoints use it for passwords.**
   - Rule: SECURITY.md documents `pa****rd` for passwords and `secr****cret` for secrets. `MaskPassword` in the same file fully masks 8 characters or fewer because a partial reveal "would disclose most or all of it".
   - Input -> result: the password `abcde` is displayed as `abcd****` (endpoint.go:110).
   - Fix: use the 8-character threshold in `MaskSecret`, and `MaskPassword` for `password` and `pfxpass`.

6. **[CONFIRMED] internal/common/validation/validation.go:14 and :53 - the email and GUID validators check less than documented.**
   - Rule: SECURITY.md, "Email addresses validated against RFC 5322 format"; docs/UNIT_TESTS.md, "`ValidateGUID()` - GUID/UUID format".
   - Input -> result: `ValidateEmail("a b@x> NOTIFY=NEVER")` passes; `serve` relies on this check, and the SMTP `RCPT TO` builder strips only CR/LF. `ValidateGUID` accepts 36 characters of `z` with dashes in place, although its own comment says "hex characters".
   - Fix: use `net/mail.ParseAddress` with an exact address match, and check for hex digits.

7. **[CONFIRMED] internal/common/retry/retry.go:121,140 - retry messages bypass the logger that quiet senders are given.**
   - Rule: common/send and common/fetch package comments, "progress goes to the *slog.Logger passed at creation". `retry` writes through the global `log.Printf`. The Graph `Sender` (msgraph/sendraw.go:47) and fetch session (fetchraw.go:82,121,147) reach it.
   - Input -> result: a throttled Graph send logs its retries to the standard `log` output, not the caller's logger or its level and format.
   - Fix: pass a `*slog.Logger` to the retry functions.

8. **[CONFIRMED] internal/devtools/release/changelog.go:35 - the release tool writes a different changelog format from the documented one.**
   - Rule: docs/RELEASE.md shows `## [2.1.0] - 2026-01-05` with `### Added`. The tool writes `# 2.1.0 — date` with `## Added`.
   - Caveat: existing ChangeLog files are mixed, and recent ones use a third style (`# Version 4.3.19`).
   - Fix: choose one format and align both.

9. **[CONFIRMED] internal/devtools/release/release.go:79 - the secret scan prints the secrets it finds.**
   - Rule: SECURITY.md, "Secrets masked in verbose output". `f.Content` is the source line, cut only at 120 characters.
   - Input -> result: a committed `password: ...` line appears in the terminal or a captured log.
   - Fix: print file, line and kind, and mask the match.

#### Baseline smells (judgement calls)

10. **[CONFIRMED] Possible Shotgun Surgery and Data Clump: adding a send backend.**
    - One new `serve` backend needs edits in at least 8 places: `backends.Set` and its loader, `NewWorkers` (five `if set.X != nil` blocks, queuecmd/worker.go:100-130), the `serve.New` parameters, the `Server` fields, `xOutgoing` (four near-identical functions, serve/queue.go:55-110), `prepareX`/`sendX`, the handler and route, and the MCP tool with `list_backends`.
    - `New(cfg, set.SMTP, set.Graph, set.GraphClient, set.EWS, set.Gmail, set.GmailService, slogger)` (serve/cmd.go:117) unpacks a type that already exists. Finding 1 is a direct result of the per-backend copies.
    - Fix: pass `*backends.Set`, and describe each backend with one small interface or table.

11. **[CONFIRMED] Possible Duplicated Code in security-relevant helpers.**
    - CR/LF stripping is implemented five times: `email.SanitizeHeaderValue`, `mime.SanitizeHeader`, `serve.sanitizeEmailSubjectInput`, and `sanitizeCRLF` in both smtp/protocol and pop3/protocol.
    - Message-ID validation exists four times: mailbox, mime, gmail, msgraph.
    - `HeldLog.WriteHeader` (queue/cli.go) repeats `summaryLogger.WriteHeader` (logger/oneline.go).
    - Fix: one shared CR/LF helper, and one Message-ID parser with stricter callers on top.

12. **[CONFIRMED] Possible Speculative Generality: exported helpers with no non-test caller.**
    - `security.MaskErrorMessage` (plus about 45 lines that reimplement `strings`), `retry.IsSMTPRetryableError`, `logger.LogVerbose`, `validation.ValidateSMTPAddress`, and `ratelimit` `Reserve` and `RPS`.
    - `MaskErrorMessage` matters most: its comment says it "should be used before logging error messages", but nothing calls it.
    - Fix: wire it in (it would help with finding 4) or delete it, and delete the rest.

#### Outside this axis
- tls/certificate.go: `getPublicKeySize` matches `*ed25519.PublicKey`, but x509 returns the value type, so Ed25519 keys report 0 bits.
- `go list -tags custom,smtp -deps` still lists the ews, gmail, jmap and msgraph packages, pulled in through `serve` and `queue`. docs/BUILD.md says "only protocols whose tag is explicitly listed are included", but also that `serve` is always compiled in. I did not measure the effect on binary size.

#### Coverage
- **Read completely:** all non-test Go in the area, except as listed below. Also SECURITY.md, .golangci.yml, docs/UNIT_TESTS.md, BUILD.md, RELEASE.md, config-file.md, and SKILL.md section 3.
- **Partly read:** wikicontent/samples.go (static sample texts, first part only); the protocol packages, only where needed to trace callers; the three 2026-12-15 reviews, with long lines cut at 500 characters.
- **Not read:** eventlog_other.go; six of the seven `protocols_*.go` files (only the EWS one was opened); most test files.
- **Earlier findings:** none of the 12 repeats a finding I saw in the 2026-12-15 reviews. I did not recheck which of those are still open.

### Standards 2: SMTP, IMAP, POP3, JMAP

All findings are traced by reading; nothing was executed except `go vet` on the jmap package (no output). Paths are relative to `C:\Workspace\_r\gomailtesttool`; `P/` = `internal/protocols/`.

#### Hard violations (documented rule broken)

**1. [CONFIRMED] P/smtp/testconnect.go:32 (same pattern in every smtp/imap/pop3/jmap action except smtp and jmap `sendmail`) - a failed file logger crashes the action.**
- Rule: `InitLoggers`, internal/common/bootstrap/bootstrap.go: "Callers decide whether a non-nil error is fatal… The file logger is nil when an error is returned."
- Every `cmd.go` warns and continues, then the action calls `csvLogger.ShouldWriteHeader()` on a nil interface.
- `gomailtest smtp testconnect --host h --logformat xml` -> nil-pointer panic. smtp, imap and pop3 do not validate `--logformat`; jmap does. An unwritable log directory has the same effect in all four.
- Fix: return a no-op `Logger` instead of nil, and validate `--logformat`.

**2. [CONFIRMED] P/imap/exportmessages.go:103-150, P/jmap/exportmessages.go:73-122, P/pop3/exportmessages.go:113-176 - `deletemessages` and `exportmessages` exit 0 when every message failed.**
- Rule: docs/actions/README.md: "Only the exit code tells the result: `0` for success, `1` for failure" (`deletemessages` is listed there).
- IMAP without UIDPLUS, with another message already flagged `\Deleted`: every delete is refused, the action returns nil, and `-q` reports success.
- POP3 is worse: if all DELE/RETR fail, it prints "No messages found" and adds a SUCCESS row.
- Fix: count failures separately from matches and return an error when any failed.

**3. [CONFIRMED] P/pop3/pop3_client.go:110 and all later reads - POP3 replies are read without a deadline.**
- Rule: internal/pop3/protocol/responses.go: `DefaultResponseTimeout` "prevents indefinite hangs when communicating with misbehaving servers". README.md rule 5 for applications: "use bounded timeouts".
- `ReadResponseWithTimeout` has no non-test caller. Only QUIT sets a deadline, and ctx is not tied to the socket.
- A server that accepts TCP and sends nothing hangs `pop3 testconnect` forever; `--timeout` covers only the dial, and Ctrl+C does not interrupt the read. `OpenFetchSession` is affected too.
- Fix: set a deadline per read and close the connection on ctx end, as `SMTPClient.abortOnDone` does.

**4. [CONFIRMED] P/smtp/config.go:196 - `SMTPINLINEATTACHMENTS` is ignored.**
- Rule: docs/config-file.md: "2. Environment variables"; docs/protocols/smtp.md:238 documents the variable.
- The env binding uses key `inlineattachments`; line 284 reads `inline-attachments`. There is no alias or `AutomaticEnv`. The other protocols bind the right key.
- Setting the variable sends mail without the inline image and without an error.
- Fix: rename the binding key to `inline-attachments`.

**5. [CONFIRMED] P/jmap/exportmessages.go:88,139 - a server-supplied ID goes unsanitized into a file path.**
- Rule: README.md rule 7 (written for companion apps): "Treat downloaded MIME… as untrusted". The shared helpers are `export.SanitizeFilename` and `export.WriteFile`.
- Only the subject is sanitized; `string(email.Id)` is appended raw. A hostile server returning id `x/../../../evil` makes `filepath.Join` resolve outside the export directory.
- It also uses `os.WriteFile`, which does not tighten the mode of an existing file; imap and pop3 use `export.WriteFile`.
- Fix: sanitize the whole name and use `export.WriteFile`.

**6. [CONFIRMED] P/jmap/config.go:385-420 and P/jmap/sendmail.go:29 - JMAP recipients are never validated.**
- Rule: SECURITY.md: "Email addresses validated against RFC 5322 format".
- SMTP calls `ValidateEmail` for To/Cc/Bcc and for template addresses; JMAP calls it nowhere. `jmap sendmail --to foo --queue=always` stores an undeliverable message and reports it as queued.
- Fix: call `validation.ValidateEmails` in `validateConfiguration` and after `resolveTemplate`.

**7. [CONFIRMED] P/pop3/listmail.go:38,59,101,121,137,155 and P/jmap/listmail.go:42 - rows do not match their header.**
- Rule: internal/common/logger/logger.go: "The row values must match the columns set by WriteHeader."
- POP3 `listmail` has 14 columns, but its failure and empty-mailbox rows have 10. In CSV the error text lands under `To`. With `--logformat json` the row is rejected, so the failure is missing from the log. JMAP's empty-inbox row has 9 of 10.
- Fix: use one row-writer function per action, as imap `writeListMailRow` does.

**8. [CONFIRMED] P/smtp/testauth.go:54,85,118,144,159,182,211,258 - SMTP writes the full username to the result log.**
- Rule: SECURITY.md: "Authentication failures log masked credentials - Format: `us****om` for usernames".
- The slog call in the same function masks it, and imap, pop3 and jmap `testauth` mask it in the CSV.
- Fix: use `security.MaskUsername` in the rows, or document the exception.

**9. [CONFIRMED] `--proxy` is accepted, validated and ignored in smtp, imap and pop3 (P/smtp/smtp_client.go:123, P/imap/imap_client.go:101, P/pop3/pop3_client.go:87).**
- Rule: SECURITY.md: "Use proxy settings to route traffic through monitoring systems".
- `ProxyURL` is read only by `ValidateProxyURL`; the connection goes direct with no warning. `MaxRetries` and `RetryDelay` are likewise never used in these packages.
- Fix: implement the options or reject them with an error.

#### Judgement calls (baseline smells)

**10. [CONFIRMED] Duplicated Code: authentication and session setup.**
- The `if strings.EqualFold(authMethod, "auto") { if config.AccessToken != "" {…` block appears 4 times in imap and 3 times in pop3, and `Auth()` then chooses again by different rules.
- They already disagree. IMAP with a token and password but no XOAUTH2 or AUTH=PLAIN prints and logs "PLAIN", while `Auth()` uses LOGIN. `SelectBestAuthMechanism`, meant for this, is unused.
- SMTP repeats connect/EHLO/STARTTLS/AUTH in `sendMail`, `testAuth` and `prepareSession`. Only the last honours `EHLOName`, and the first two write no result row if the post-TLS EHLO fails.
- Fix: one "open authenticated session" function per protocol that returns the method used.

**11. [CONFIRMED] Duplicated Code / Data Clumps: command and row boilerplate.**
- The same `RunE` body (bind, load config, validate, signal, quiet, loggers, run) is copied in 24 subcommands across the four `cmd.go` files. Finding 1 exists in 22 of them for this reason.
- `sendmail.go` repeats `config.ConnectAddress, config.From, strings.Join(config.To, ", ")…` in 10 rows.
- Fix: a shared `runAction(v, action, fn)` helper and a `sendMailRow(status, tls, err)` builder.

**12. [CONFIRMED] Speculative Generality: code with no non-test caller, and a field that does nothing.**
- P/jmap/cmd.go:277 sets `cfg.Prepared = m`, but no jmap code reads it, although config.go says "send this message, already built from the other fields". The direct attempt rebuilds the message and reads attachments again.
- Unused in smtp: `parseBoolEnv`, `buildMIMEMessage`, `sanitizeEmailHeader`, `priorityHeaderLines`, and the `MAILFROM`/`RCPTTO`/`AUTH`/`VRFY`/`EXPN` builders. SECURITY.md's CRLF claim rests partly on those builders; real sends use `net/smtp`.
- Unused in jmap/protocol: `NewMailboxGetRequest`, `ParseEmailSetResponse`, `GetCoreCapability`, `GetMailCapability`.
- Fix: delete them, and make jmap `sendMail` use `Prepared` or drop the field.

#### Outside this axis (for the Spec reviewer)
- internal/smtp/protocol/capabilities.go:92: `GetMaxMessageSize` discards the parsed value (`_, err := parseSize(...)`) and always returns 0, so the Exchange size line is never printed.
- internal/pop3/protocol/responses.go:106: EOF in the middle of a multiline reply counts as success, so a truncated message is exported as complete.

#### Earlier findings
From the 2026-12-15 full review, 1.1 (AUTH without TLS) is fixed in the smtp, imap and pop3 CLI and fetch/send paths. `imap.OpenMailbox` lacks the guard, but its only caller (warmingup) requires `imaps` or `starttls`. 1.3 (JMAP `http://` host) is fixed for `--host`.

#### Coverage
- **Read completely:** all non-test Go files in the eight packages, SECURITY.md, .golangci.yml, docs/config-file.md, section 3 of the code-review skill, and the shared bootstrap, masking, quiet, oneline, fetch, mailbox, send.go and export code.
- **Read in part:** README.md (application rules), docs/actions/README.md, docs/actions/deletemessages.md, docs/queue.md, `SendOrQueue`, the logger package, warmingup `open.go`. The earlier reviews were only searched by keyword.
- **Not read:** test files (only searched), docs/RELEASE.md, and the bodies of docs/BUILD.md and docs/UNIT_TESTS.md (headings only).

### Standards 3: EWS, Microsoft Graph, Gmail

#### Hard violations (documented rule or contract)

**1. [CONFIRMED, reproduced] ews/testconnect.go:22, plus 12 more EWS handlers: nil file logger causes a panic.**
- Rule: "The file logger is nil when an error is returned" (`bootstrap.InitLoggers` doc). `ews/cmd.go` treats that error as a warning and continues.
- Every EWS action except sendmail/draft calls `csvLogger.ShouldWriteHeader()` with no nil check. Only `writeSendMailRow` checks. msgraph and gmail are nil-safe.
- Input: `gomailtest ews testconnect --host 127.0.0.1 --port 1 --logformat xml` gives a WARN, then `panic: nil pointer dereference` (run with the existing `bin/gomailtest.exe` 4.3.19). An unwritable temp directory should do the same (not run).
- Fix: use the nil-safe `logger.Results`, as gmail and msgraph do.

**2. [CONFIRMED] msgraph/handlers.go:486 and cmd.go:366: a failed `sendinvite` exits 0.**
- Rule: "Operation actions (testconnect, testauth, sendmail, ...) report only through the exit code" (`common/quiet` package doc). `docs/actions/README.md` lists `sendinvite` as one: "`0` for success, `1` for failure".
- `createInvite` returns nothing, and the command then does `return nil`.
- Input: Graph answers 403. Exit code is 0, `--quiet` is silent, and `--oneline` prints `SUCCESS`.
- Fix: return the enriched error, as the gmail and EWS versions do.

**3. [CONFIRMED] gmail/handlers.go:446-464 and ews/exportmessages.go:155-233: `deletemessages` exits 0 even if every delete fails.**
- Rule: same as finding 2; `deletemessages` is listed as an operation action.
- The docs tolerate failed rows inside a successful run (`failed=N`), but 0 of N deleted also returns nil. EWS prints no per-message reason either; it goes only to the log.
- msgraph `removeMessages` does it right: `errors.Join(removalErrors...)`.
- The export loops share the pattern: gmail :386, msgraph :1443 (including `--delete`), EWS :154.
- Fix: return a joined error, at least when nothing succeeded.

**4. [CONFIRMED] gmail/testconnect.go:60,137 and msgraph/testconnect.go (same code): proxy password is logged in clear.**
- Rule: "Secrets masked in verbose output" and "Passwords not logged in CSV files" (SECURITY.md). `ValidateProxyURL` documents `http://username:password@proxy...` as supported.
- `logDebug(..., "proxy", config.ProxyURL)` prints the full URL with `--verbose`.
- If the URL does not parse (e.g. `http://svc:p^ss@proxy:8080`), `invalid proxy URL %q` goes to stderr and into the CSV `Error` column.
- gmail and msgraph never call `validation.ValidateProxyURL`; EWS does.
- Fix: validate up front, log `u.Redacted()`, and leave the raw URL out of errors.

**5. [CONFIRMED] msgraph/auth.go:253-254: verbose mode shows too much of the token.**
- Rule: "Tokens are truncated (shows first 10 characters: `eyJ0eXAi...`)" (SECURITY.md, Verbose Mode Security).
- The code prints the first 20 and last 20 characters. A 41-character opaque token is shown except for one character.
- Fix: use `security.MaskAccessToken`, and align the SECURITY.md wording with it.

**6. [CONFIRMED] msgraph/config.go:206-264: two documented environment variables are never bound.**
- Rule: environment variables rank second in precedence, above the config file (`docs/config-file.md`). Flag help says `(env: MSGRAPHVIEWTYPE)` and `(env: MSGRAPHINVITESUBJECT)`; `docs/actions/getschedule.md` also lists the first.
- `viewtype` and `invite-subject` are missing from `BindEnvs`.
- Input: `MSGRAPHVIEWTYPE=free` still prints the merged view.
- Fix: add both bindings, plus a test comparing the `(env: X)` help text with `BindEnvs`.

**7. [CONFIRMED] gmail/fetchraw.go:47-52: an empty folder searches all mail, not the inbox.**
- Rule: "Empty means the protocol default (INBOX / inbox)" (`common/fetch`, `Criteria.Folder`). EWS and msgraph comply.
- With `Folder == ""` no label is added to the query.
- Input: `dmarcanalyzer collect` over Gmail without `--folder` also reads archived and sent mail, and `Delete` can then act on it.
- Fix: default to `label:"INBOX"`, or change the contract.
- [PLAUSIBLE] `Subject` is specified as a "case-insensitive substring filter", but Gmail `subject:"..."` matches whole words. Not checked against the live API.

**8. [CONFIRMED] ews/config.go:389-612: recipient addresses are not validated.**
- Rule: "Email addresses validated against RFC 5322 format" (SECURITY.md).
- Only the autodiscover username is checked. `To`, `Cc` and `Mailbox` are not; gmail and msgraph call `validateEmails`.
- Input: `ews sendmail --to foo` is sent to Exchange instead of failing validation. Values are XML-escaped, so this is not an injection.
- Fix: call `validation.ValidateEmails` for these fields.

#### Judgement calls (baseline smells)

**9. [CONFIRMED] Duplicated Code / Shotgun Surgery: command lifecycle.**
- The bind, load config, validate, signal, quiet, loggers (and, in msgraph, proxy) block is pasted 16 times in `ews/cmd.go` and 16 times in `msgraph/cmd.go`.
- `gmail/cmd.go:64` already has `setup()`. The copies have drifted: some EWS commands add the "Run '... --help'" hint and others do not.
- Fix: add the same `setup()` to EWS and msgraph.

**10. [CONFIRMED] Duplicated Code: EWS SOAP handling.**
- `ResponseClass != "Success"` is hand-checked 15 times in 13 files, although `checkResponse` (rawapi.go:149) also handles SOAP faults.
- The `GetUserAvailabilityRequest` template exists four times (three in `soap_bodies.go`, one in `availability.go`), with two sets of response types.
- Fix: build the CLI handlers on `QueryAvailability` and `checkResponse`.

**11. [CONFIRMED] Duplicated Code: helpers copied between protocols.**
- `gmail/testconnect.go` and `msgraph/testconnect.go` (226 lines each) differ only in endpoint and wording. The msgraph comment "the API-based gmail protocol omits it" is now false.
- `parseFlexibleTime` and `certCSVFields` exist three times each.
- `gmail/utils.go` `retryGmail` reimplements `retry.RetryWithBackoffFunc` and has already diverged: it ignores `Retry-After`, while its own error text reports that value.
- Fix: move the probe and time parsing to `internal/common`; pass a Gmail classifier to the shared retry.

**12. [CONFIRMED] Data Clumps: msgraph/handlers.go:312, 431, 1404, 1574, 1656.**
- `SendEmail(ctx, client, senderMailbox, to, cc, bcc, subject, textContent, htmlContent, attachmentPaths, config, logger)` takes values that are already in `config`, then copies them back into a config copy (:317-319). `removeMessages` takes 13 parameters.
- Fix: pass `*Config` only, as gmail does.

#### Coverage
- **Read completely:** all non-test Go in the three packages, except as listed below; `common/{send,fetch,mailbox,quiet,oneline,export,retry,errclass,bootstrap,security,validation,network}`; `docs/config-file.md`; section 3 of the code-review skill.
- **Read in part:** `ews/config.go` lines 1-89 not read; long flag-help lines in `ews/cmd.go` and `msgraph/cmd.go` were cut; SECURITY.md except its last part; `docs/actions/README.md`; the first 80 lines of the 2026_12_15 reviews, the rest only searched by keyword. No overlap found with these findings.
- **Not read:** `.golangci.yml`, `docs/UNIT_TESTS.md`, `docs/BUILD.md`, `docs/RELEASE.md`, and the test files.
- No tests, vet or builds were run. The only execution was the existing binary against 127.0.0.1 (finding 1). No repo files were changed.

### Standards 4: Applications

I traced every finding by reading the code. I ran no app and no test. `go vet ./apps/...` printed nothing.

#### Hard violations (documented rule or contract broken)

**1. [CONFIRMED] `address:` on an endpoint changes the server the app dials.** apps/warmingup/internal/cli/open.go:45, 68; apps/HybridTest/internal/backend/backend.go:66, 77
- Rule, internal/common/endpoint/endpoint.go: "Settings use the flag names of `gomailtest <protocol>`". There, `--address` means "connect to this IP/hostname instead of --host".
- Both apps reuse the key for the mailbox's SMTP address: `addressOf` (warmingup config.go:474) and `AddressOf` (HybridTest config.go). They still pass the whole settings map to `ConfigFromViper`, which sets `ConnectAddress`.
- Input: the shipped apps/warmingup/deploy/warmingup.yaml `fastmail1` (jmap, `address: you.seed@fastmail.com`). Result: jmap_client.go dials `you.seed@fastmail.com:443`, so the target can never be opened.
- warmingup IMAP targets and HybridTest external IMAP/POP3 mailboxes with `address:` fail the same way. EWS has no such flag and is unaffected.
- Fix: remove `address` from the map before calling `ConfigFromViper`, or rename the app key.

**2. [CONFIRMED] Proxy passwords are printed in clear text by `validate`.** internal/common/endpoint/endpoint.go:92-113, called from TestMailFlow validate.go and HybridTest cli.go:166
- Rules: SECURITY.md, "Full credentials are never displayed"; HybridTest README, secrets "are masked in all output".
- `validation.ValidateProxyURL` documents `http://username:password@proxy...` as a supported form, but `proxy` is not in `secretKeys`.
- Input: `proxy: http://u:${PW}@proxy:8080`. Result: the expanded password appears on stdout.
- Fix: mask URL userinfo in `MaskedSettings`.

**3. [CONFIRMED] `dmarcanalyzer collect|run imap --imaps` without `--port` uses port 143; `pop3 --pop3s` uses 110.** apps/DMARCanalyzer/internal/cli/collect.go:100, 112
- Rule: the app's own root help example (root.go:31) is `collect imap --host ... --imaps` with no port.
- The 143→993 and 110→995 switch is in the protocols' `validateConfiguration`, which `OpenFetchSession` does not call. The other three apps patch the port themselves; this one does not. Result: implicit TLS against a plaintext port.
- `requireServer` (line 123) checks only for empty values, so SECURITY.md "Hostnames validated for proper format" is also skipped.
- Fix: put port defaulting and host/port validation in an exported `PrepareConfig` for imap and pop3, as ews already has.

**4. [CONFIRMED] `testmailflow service install` ignores `datadir` from the config file.** apps/TestMailFlow/internal/cli/service.go:64-66
- Rules: docs/config-file.md, flags > env > config file > defaults; the package comment in TestMailFlow config.go says the same.
- `install` never loads the `testmailflow:` section. It falls back to `ServiceDataDir()` and registers that as an explicit `--datadir`, which then beats the file.
- Input: `testmailflow: {datadir: D:\tmf}`. Result: the service writes to %ProgramData%, while `status --config` reads D:\tmf.
- Fix: load the section first, as warmingup's `planService` does through `loadConfig`.

**5. [CONFIRMED] An invalid `check.delete` silently becomes false.** apps/TestMailFlow/internal/config/flows.go:220, `f.Delete, _ = toBool(chk["delete"])`
- Rule: the `LoadPlan` comment says it "validates everything before any network work".
- Input: `delete: yes`, which yaml.v3 decodes into `any` as the string "yes". Result: `validate` passes and probes pile up in the mailbox. HybridTest rejects the same input.
- Fix: return an error when the value is present but not boolean.

**6. [CONFIRMED] Untrusted text reaches the terminal unsanitized in DMARCanalyzer.** apps/DMARCanalyzer/internal/cli/extract.go:70
- Rule: README line 130, "Untrusted report content is escaped in every format (... terminal control characters stripped ...)"; render.go repeats it.
- Input: anyone mails the rua address a corrupt attachment whose RFC 2047 filename decodes to `ESC[2J.zip`. The name goes `decodeWord` → `Unpack` error → `ErrorList` → printed raw by `collect` and `extract`.
- The same gap exists for server error text, where the rule is only the comment in TestMailFlow report/render.go: run.go:152, 190, validate.go:128, and HybridTest `errText` (suite.go:372), which collapses whitespace but keeps ESC.
- Fix: one shared sanitizer (see 8), applied at these prints.

#### Judgement calls (baseline smells)

**7. Duplicated Code / Shotgun Surgery: endpoint-to-protocol mapping, 3 apps.** TestMailFlow open.go:36-218, HybridTest backend.go:44-242, warmingup open.go:38-215
- The `xxxConfig(ep)`, `checkEndpoint`, `Sender` and `Fetcher` code is almost identical in the first two; warmingup repeats part of it.
- It has already diverged. HybridTest's smtp check lacks the port check and the `smtps`/`starttls` and `starttls`/`no-starttls` exclusivity checks, so `validate` accepts `port: 70000`. Findings 1 and 3 come from the same split.
- Fix: one shared opener package. It must import internal/protocols, so place it beside those packages rather than in internal/common.

**8. Duplicated Code: output sanitizing, 4 variants.** TestMailFlow `clean`, DMARCanalyzer `sanitizeCells`, warmingup `oneLine`, HybridTest `errText`
- `csvSafe` also exists twice with different rules, and warmingup's CSV report has none.
- Fix: a small internal/common package for terminal-safe and CSV-safe text.

**9. Duplicated Code: Windows service command, 2 places, diverged on protection.** TestMailFlow service.go, warmingup service.go
- The `simple(...)` uninstall/start/stop/status block is copied.
- Only warmingup restricts the data directory ACL. Its `winacl` package says "Unix permission bits such as 0600 have no effect on Windows", yet TestMailFlow relies on `MkdirAll(dataDir, 0o700)` under %ProgramData%.
- Fix: move `winacl` and the command builder to internal/common and use both in TestMailFlow.

**10. Duplicated Code: SQLite bootstrap, 3 places.** `store.Open` in DMARCanalyzer store.go:34, TestMailFlow store.go:83, warmingup store.go:101
- Same directory, 0600 file, DSN, WAL and `SetMaxOpenConns(1)` steps. Two copies have a `user_version` migration; warmingup has none, so a later schema change there has no upgrade path or "newer database" check.
- Fix: a shared `Open(ctx, path, schema, version)`.

**11. Duplicated Code: smaller helpers.**
- warmingup inspect.go:32, 63-85 repeats `verdictPattern`, the Received-date parsing and the verdict loop of internal/common/probe/probe.go:92, 119-170.
- `lower`, `str`, `strList` and `contains` are in both TestMailFlow flows.go and HybridTest config.go.
- DMARCanalyzer `ParseRelative` overlaps `endpoint.ParseDuration`.
- The 5-value check schedule is in TestMailFlow flows.go:27 and warmingup engine.go:41.
- Fix: export the probe helpers and move the YAML helpers next to package `endpoint`.

#### Earlier findings still open
From CODE_REVIEW_AND_IMPROVEMENTS_2026_12_15_hybridtest.md: 1.1 (free/busy passes on another appointment), 1.2 (one endpoint in two roles), 1.3 (no Junk lookup for IMAP/Gmail). Item 2.2 (SMTP AUTH without TLS) now has a guard, `refusePlaintextCredentials` in smtp/sendraw.go; I did not trace its call site.

#### Coverage
- **Read completely:** all non-test Go files of the four apps.
- **Read in internal/common:** bootstrap, endpoint, send, fetch, mailbox, probe, export, eventlog, errclass, svc (Windows), masking and the daily log writer.
- **Read in part:** SECURITY.md, docs/UNIT_TESTS.md, the protocol packages (only the config, client and fetch/send code these paths reach), docs/BUILD.md and docs/RELEASE.md (keyword search only).
- **Not read:** SQL schemas, the DMARC HTML template, most tests, and the warmingup and DMARCanalyzer READMEs beyond the matched lines.

## Spec

### Spec 1: Core, queue, serve, devtools

All findings come from tracing code; no tests or builds were run. Claiming, leases, `Idempotency-Key` handling, expiry and "keep trying to record a delivery" otherwise match docs/queue.md. The problems are in failure classification, stale pauses and what `serve` copies from its environment.

1. **[CONFIRMED] internal/serve/send.go:109 (`prepareSMTP`) and :184 (`prepareMsgraph`) - server-side content settings leak into every API message.**
   - Spec (docs/protocols/serve.md): "Each request carries only message content"; "Attachments are not supported via the REST API".
   - EWS and Gmail clear these fields, and tests guard that. SMTP keeps `BodyHTML`, `Attachments`, `InlineAttachments`, `Headers`, `MessageID` and `MessageIDSuffix`. Graph clears only `AttachmentFiles`.
   - `MSGRAPHMIMEBASE64` set: `msgraph.BuildQueued` sends that file instead of the request, to the file's recipients, and the client gets 200 or 202.
   - `SMTPMESSAGEID` set: every message has the same Message-ID.
   - `SMTPBODYHTML` or `attachments:` in the `smtp:` config section: added to every message.
   - Base `SMTPPRIORITY`/`MSGRAPHPRIORITY` also overrides the documented default `normal`.
   - Fix: clear the same content fields as the EWS and Gmail paths, plus `MIMEBase64` and priority.

2. **[CONFIRMED] internal/protocols/smtp/sendmail.go:42-45 with session.go:124-152 - in `auto` mode, an SMTP connection lost before DATA is not queued.**
   - Spec (docs/queue.md): `auto` queues after "a connection that was refused, timed out or broke before the message was transferred".
   - Once `composed` is true, every non-reply error becomes `Temporary`, which `WorthQueueing()` rejects.
   - The server drops the connection at MAIL FROM, RCPT TO or before the 354 reply: `sendmail` exits 1 (not 75) and `serve` answers 500 (not 202). With an idempotency key the message is stored as `failed`.
   - Fix: have `SMTPClient.SendMail` mark errors before the 354 reply as `Unreachable`.

3. **[CONFIRMED] internal/common/send/verdict.go:201-205 - an unreachable HTTP proxy is not seen as "no connection".**
   - Spec: same line as finding 2, and "No connection ... The whole route is paused ... No attempt is counted".
   - Go wraps proxy failures in an outer `net.OpError{Op: "proxyconnect"}`. `errors.As` stops there, and the code accepts only `Op == "dial"`.
   - `ews sendmail --proxy` with the proxy down: exit 1, nothing queued. In a worker, each message counts an attempt and backs off up to 64 minutes, and the route is not paused.
   - Graph and Gmail are affected too when the token is already available.
   - Fix: also accept `proxyconnect`, or search the chain for a dial error.

4. **[CONFIRMED] internal/protocols/smtp/session.go:69 - a low `SMTPRATELIMIT` pauses a healthy server, or stops delivery completely.**
   - Spec: "`SMTPRATELIMIT` applies to all SMTP workers together".
   - Connect, EHLO, STARTTLS, EHLO and AUTH each take a token, all within the 1-minute setup timeout. `rate.Wait` fails at once if the wait would pass the deadline. That error is classified as `Setup`, so the route is paused.
   - Below about 0.067/s (4 per minute) with STARTTLS and login, a session never opens and messages expire.
   - With the default 4 workers connecting together, pauses start below about 0.3/s.
   - Fix: wait for the limiter outside the setup timeout, or limit messages instead of commands.

5. **[CONFIRMED] internal/queue/route.go:91, only callers worker.go:280 and cli.go:129 - a pause outlives its messages, so `/health` can say `paused` forever.**
   - Spec: "`paused` (a server refuses messages)".
   - A `paused_routes` row is removed only after a trial or a successful direct send. `Expire`, `Purge` and the sweep never remove it.
   - One CLI `sendmail` to an unreachable lab host, using the shared database: `serve` never delivers that route, the message expires, and `/health`, `GET /queue` and `queue list` still show the pause.
   - Fix: in the sweep, delete pauses that have ended and whose route has no unfinished messages.

6. **[CONFIRMED] internal/backends/backends.go:66-71 - `MSGRAPHPROXY` and `GMAILPROXY` are not per backend.**
   - Spec (serve.md): each is listed as the proxy URL of its own backend.
   - Both overwrite the process-wide `HTTP_PROXY`/`HTTPS_PROXY`. Gmail loads last, so with both set Graph also uses the Gmail proxy. With only one set, the other backend uses it too.
   - I did not trace the Graph and Google SDK transports, but the code relies on them reading these variables.
   - Fix: give each client its own transport with an explicit proxy.

7. **[CONFIRMED] internal/devtools/release/prompt.go:38-43 with release.go:162, 179 - end of input counts as "yes" for pushing the branch and the release tag.**
   - Spec (docs/RELEASE.md): the tag push "is the trigger for the automated build pipeline".
   - `PromptYesNo` returns `defaultYes` on EOF. Each prompt also creates a new `bufio.Scanner`, so with piped input the first one swallows the later answers.
   - Ctrl+Z/Ctrl+D or piped answers therefore push the branch and tag without a confirmation.
   - Fix: return an error on EOF and share one reader.

8. **[CONFIRMED] internal/devtools/release/version.go:49 with release.go:241-272 - the tool cannot release the version it prepared.**
   - Step 13 creates `bX.Y.Z` and already writes X.Y.Z to version.go. The next run offers only X.Y.Z+1 or the next minor.
   - Entering the current version fails with "version line not found or unchanged". Today, 4.3.19 cannot be released with the tool.
   - Fix: offer the current version if it has no tag, and accept an unchanged version.

9. **[CONFIRMED] internal/queue/worker.go:254-263 - stopping a worker during a trial lengthens the pause.**
   - Spec: the pause doubles if the server does not answer the trial; the code comment for shutdown says "the next start continues with it".
   - `finishTrial` runs before the shutdown check. The cancelled send is `Temporary`, so the pause doubles (up to about 17 minutes) with "context canceled" as the reason. `endTrial` then finds no owner to clear.
   - It needs a trial that is still running after the 10-second grace period.
   - Fix: check `sendCtx.Err()` before `finishTrial`.

10. **[CONFIRMED] internal/queue/route.go:155, called from worker.go:135 - one stopping worker hides the others.**
    - Spec: "`stalled` (no worker was active in the last minute ...)".
    - The `workers` table has one row per route, and `workerGone` deletes it. If `queue run` ends beside a running `serve`, `/health` says `stalled` (when no other route has a worker) and `sendmail` prints "Worker: NONE active" for up to 15 seconds.
    - Fix: key the row by route and process.

11. **[CONFIRMED] internal/devtools/env/env.go:62 - the documented PowerShell command does not work.**
    - Spec (its help text): "PowerShell: gomailtest devtools env clear | ForEach-Object { Invoke-Expression $_ }".
    - The output is always `unset NAME`, which PowerShell does not have, so the variables, including the secret, stay set.
    - Fix: add a shell option, or print `Remove-Item Env:NAME`.

**Read completely**
- All non-test Go in internal/queue (with both schema files), queuecmd, backends, serve and devtools/release; in cmd, `main.go`, `oneline.go` and `root.go`.
- In internal/common: send, errclass, oneline, quiet, ratelimit, retry, bootstrap, logger, mime, email, template, timeslot, export, security, probe, endpoint, svc.
- As queue callers: SMTP `session.go`, `enqueue.go` and `sendmail.go`, and `queue.go` of msgraph, gmail, ews and jmap.
- All the specs you named.

**Partly read:** `validation.go`, `network.go`, `wikicontent.go`, eventlog, devtools/env, and the SMTP client and config files of the protocols.

**Not read:** common/tls, common/mailbox, most of common/fetch, wikicontent `rfc.go`, `poetry.go` and `history.go`, the one-line protocol files in cmd, and most tests. From the 2026-12-15 reports I read only headings and the lines that mention `serve` or the queue; none of the findings above appear there.

### Spec 2: SMTP, IMAP, POP3, JMAP

#### Spec axis: SMTP / IMAP / POP3 / JMAP

Paths are under `C:\Workspace\_r\gomailtesttool\`. All findings come from reading code; nothing was run against a server.

1. **[CONFIRMED] internal/protocols/smtp/smtp_client.go:634 and internal/pop3/protocol/responses.go:134 - a rejected OAuth token is reported as a successful login.**
   - Spec: "`AUTH` accepted" / "login accepted" proves success (docs/actions/testauth.md).
   - SMTP: the server answers a bad token with `334 <base64 JSON>`. `xoauth2Auth.Next` returns `nil, nil`, and Go 1.27 `smtp.Client.Auth` leaves its loop on a nil response with a nil error. `testauth` prints success and exits 0.
   - In `sendmail` and the queue, MAIL FROM is then consumed as the SASL reply. The resulting 5xx is classed Permanent, so queued messages fail at once. docs/queue.md says "login or access refused" pauses the route.
   - `loginAuth.Next` (:618) has the same fault for prompts such as `User Name`.
   - POP3: `+ <base64 error>` is parsed as `Success: true`, so `authXOAUTH2` returns nil.
   - Fix: return a non-nil empty slice or an error from SMTP `Next`; treat a POP3 `+ ` continuation as not yet authenticated.

2. **[CONFIRMED] smtp_client.go:786 - GSSAPI never completes the SASL exchange.**
   - Spec: "GSSAPI/Kerberos 5 authentication (SASL GSSAPI, RFC 4752) is now supported" (migration/3.3.5_GSSAPI_SMTP.md).
   - Step 1 returns `nil, nil` for the AP_REP challenge, so `Auth` stops with success and step 2 (security layer) is unreachable. `testauth` reports success before the server's 235, and `sendmail` breaks at MAIL FROM.
   - Fix: return `[]byte{}` in step 1.

3. **[CONFIRMED] imap/exportmessages.go:151, pop3/exportmessages.go:174, jmap/exportmessages.go:123 (in internal/protocols) - exit code 0 when every delete or export failed.**
   - Spec: "Only the exit code tells the result: `0` for success, `1` for failure", with `deletemessages` listed (docs/actions/README.md).
   - Per-message errors only `continue`. `imap deletemessages -q` with 0 of 5 deleted exits 0. POP3 also logs a SUCCESS row, "No messages found", when every matching DELE failed.
   - Fix: return an error when any matched message failed.

4. **[CONFIRMED] imap/exportmessages.go:123, pop3/exportmessages.go:151 - exports overwrite each other; with `--delete` this loses mail.**
   - Spec: "saves each as a `.eml` file"; "Delete each message after it is exported" (docs/actions/exportmessages.md).
   - The IMAP name is `msg_{uid}.eml` in one folder per day, and `export.WriteFile` truncates existing files. Export UID 5 from INBOX, then UID 5 from Archive on the same day: the first file is gone, and so is its original. POP3 collides on duplicate Message-IDs.
   - Fix: create with O_EXCL plus a suffix, or add account/mailbox to the name.

5. **[CONFIRMED in code; the server behaviour is from general knowledge] imap/imap_client.go:128, 417 - UIDPLUS is judged from capabilities read before login.**
   - Spec: "on servers without UIDPLUS, expunge is refused when other messages are already marked deleted" (docs/protocols/imap.md).
   - `c.caps` is set only in `Connect`. Servers that advertise UIDPLUS only after login (Dovecot by default) take the fallback: refusal, or a plain EXPUNGE that can also remove messages another client flags in between.
   - Fix: refresh `c.caps` after authentication.

6. **[CONFIRMED] internal/pop3/protocol/responses.go:92 - a connection closed in the middle of RETR counts as a complete message.**
   - Spec: "exports each match's full message (via `RETR`)" (docs/protocols/pop3.md).
   - EOF before the final `.` breaks the loop without an error, so a truncated `.eml` is logged as SUCCESS. `fetchSession` also hands the truncated message to its consumer (DMARCanalyzer).
   - Fix: return `io.ErrUnexpectedEOF`.

7. **[CONFIRMED in code; Fastmail's hosts not checked] internal/protocols/jmap/jmap_client.go:33 - `ServerName` is fixed to `--host` for every URL.**
   - Spec: "downloads each match's raw RFC822 content via the JMAP blob endpoint"; Fastmail is a named provider (docs/protocols/jmap.md).
   - RFC 8620 lets `apiUrl`, `uploadUrl` and `downloadUrl` be on other hosts. Those then get the wrong SNI and fail certificate verification. `--address` likewise redirects all of them to one IP.
   - Fix: leave `ServerName` empty and override the dial address only for `--host`.

8. **[CONFIRMED] smtp_client.go:123, imap_client.go `Connect`, pop3_client.go `Connect` - documented network flags do nothing.**
   - Spec: "`--proxy` | HTTP/HTTPS/SOCKS5 proxy URL" (smtp.md; also imap.md, pop3.md); "`--maxretries` | Maximum retry attempts" and `--retrydelay` (imap.md, pop3.md).
   - `ProxyURL` is only validated; `MaxRetries` and `RetryDelay` are never read. With `--proxy` the tool connects directly, so a proxy test gives a false result.
   - IMAP also ignores `--timeout` (go-imap's fixed 30 s dialer is used), except in `teststarttls`.
   - Fix: implement the flags, or reject and undocument them.

9. **[CONFIRMED] internal/protocols/smtp/config.go `BindEnvs` (:196) - documented variables are ignored or misparsed.**
   - Spec: `SMTPSUBJECT`, `SMTPINLINEATTACHMENTS`, and `SMTPHEADER` "use comma-separated values" (smtp.md).
   - `subject` has no binding. `inlineattachments` is bound, but `inline-attachments` is read. `GetStringSlice` splits environment strings on whitespace, so `SMTPHEADER="X-Test: hello"` fails validation. `SMTPTEMPLATEVARS` and `JMAPTEMPLATEVARS` split the same way.
   - Fix: correct the keys and parse the list variables explicitly.

10. **[CONFIRMED] internal/protocols/smtp/sendmail.go:429 - `--bodyhtml` alone does not send HTML only.**
    - Spec: "`--bodyhtml` alone sends an HTML-only message" (smtp.md).
    - `config.Body` keeps its default, so the message is `multipart/alternative` with the text "This is a test message from smtptool". The same happens with an HTML `--template`.
    - Fix: clear the default body when HTML is given and no body was set.

11. **[CONFIRMED] internal/jmap/protocol/methods.go:177 - `listmail` requests no sort order.**
    - Spec: "Defaults to the 3 most recent messages" (jmap.md).
    - `Email/query` is sent without `sort`; RFC 8620 then leaves the order to the server, so the three messages may be any three.
    - Fix: sort by `receivedAt` descending and keep the ID order after `Email/get`.

12. **[CONFIRMED] pop3/exportmessages.go:121 - an encoded subject never matches.**
    - Spec: "`--subject` | Subject substring to search for" (pop3.md).
    - The raw header is compared, so `=?UTF-8?B?...?=` does not match `Zażółć`. `fetchraw.go` decodes it correctly.
    - Fix: use the same `WordDecoder` here.

**Earlier finding still open:** CODE_REVIEW_AND_IMPROVEMENTS_2026_06_13.md 1.3, "Related gap". POP3 commands still have no read deadline and ignore the context, so `pop3 testconnect --port 995` without `--pop3s` can hang, and Ctrl+C does not interrupt it.

**Confirmed but left out because of the 12-finding limit:**
- APOP is documented but always returns "disabled" (pop3_client.go:284).
- `pop3 testconnect --starttls` exits 0 when STLS fails (testconnect.go:57).
- IMAP export marks messages as read (`BODY[]` without PEEK, imap_client.go:387); this is undocumented.
- POP3 `listmail` failure rows have 10 of 14 columns, so the error lands under `To` in CSV and the row is dropped with `--logformat json`.
- IMAP `testconnect` logs "IMAPS" or "STARTTLS" as `TLS_Version`.

#### Coverage
- **Read completely:** all non-test Go in the eight packages, except the parts below. Also smtp.md, imap.md, pop3.md, jmap.md, queue.md, the three migration/3.3.* files, and the action pages for the actions these protocols offer, plus draft.md.
- **Read partly:** the first ~100 lines of `jmap/cmd.go`, the first ~60 to 150 lines of the IMAP, POP3 and JMAP `config.go`, and `pop3/cmd.go` (grep only). Of the shared packages, only what the traced paths needed (export, mime, template, email, send, oneline, bootstrap, logger).
- **Not read:** the calendar and token action pages, `internal/queue`, most tests, and earlier reviews beyond keyword searches. An overlap with an older finding is therefore possible.
- No tests, vet or builds were run, and nothing in the repo was changed.

### Spec 3: EWS, Microsoft Graph, Gmail

Everything is traced by reading. No tests, builds or live servers were used.

**1. [CONFIRMED] ews/ews_client.go:188 - `ews --mailbox` does not impersonate; it only sends an `X-AnchorMailbox` routing header.**
- Spec: docs/protocols/ews.md: "`--mailbox` | Target mailbox SMTP address for impersonation (most actions)"; also the flag help, actions/testauth.md and actions/listfolders.md.
- The SOAP envelope has no `ExchangeImpersonation` header. Comments in sendraw.go and fetchraw.go, and migration/4.4.0, already say "there is no impersonation".
- Input: service account plus `--mailbox target@…`. `testauth` passes without testing access to the target. `sendmail` sends as the service account. `deletemessages` deletes from the service account's own mailbox.
- Fix: add `<t:ExchangeImpersonation>` when `Mailbox` is set (not for `freebusy`), or correct all docs and reject the flag on write actions.

**2. [CONFIRMED] msgraph/handlers.go:1144 - `findtimeslot` ignores Graph's per-recipient error and reports the person as free.**
- Spec: actions/findtimeslot.md: "The busy times come from the server".
- `ScheduleInformation.GetError()` is read only in calendarapi.go:155. EWS and Gmail do check it.
- Input: mistyped address, or no free/busy access. The result has no items, so the first 3 working-hour slots are printed as free with exit 0. `getschedule` (:817) fails, but only with "empty availability view returned", which hides the cause.
- Fix: return `GetError()` code and message in both handlers.

**3. [CONFIRMED] gmail/handlers.go:828 - `--subject` can inject Gmail search operators, including into `deletemessages`.**
- Spec: docs/protocols/gmail.md: "`--messageid` and `--subject` are validated to block search-operator injection".
- `validateSearchSubject` rejects only empty, oversized and control-character input; the value goes into `subject:(%s)`.
- Input: `--subject "x) OR (in:inbox"` gives `subject:(x) OR (in:inbox)`, so up to `--count` unrelated inbox messages are trashed without a prompt.
- Fix: quote the subject and reject `"`, as `buildFetchQuery` does, or reject parentheses, braces and quotes.

**4. [CONFIRMED] msgraph/handlers.go:1830 (and :1546) - messages with the same Message-ID overwrite each other's export, then `--delete` removes both.**
- Spec: docs/protocols/msgraph.md: "Move the message to Deleted Items only after it is exported".
- The file name is built only from the Internet Message-ID, and the search covers all folders.
- Input: a mail sent to yourself with a Sent Items copy. Both write the same `msg_….eml`, the tool says "exported 2/2", one file remains and both originals are deleted. With `--permanent` that copy is unrecoverable.
- Fix: add a part of the Graph ID to the name, or refuse to overwrite within a run.

**5. [CONFIRMED] ews/exportmessages.go:231, gmail/handlers.go:462, msgraph/cmd.go:366 - failed operations exit 0.**
- Spec: actions/README.md, quiet mode, listing `sendinvite` and `deletemessages`: "Only the exit code tells the result: `0` for success, `1` for failure".
- Input: every delete is refused (403). EWS and Gmail `deletemessages` return nil. EWS does not even print the reason; it is only in the log file. msgraph `removemessages` does this correctly with `errors.Join`.
- All three `exportmessages`, including `--delete` on EWS and msgraph, also return nil when every item fails.
- msgraph `sendinvite` never returns its error. actions/sendinvite.md documents that, but it contradicts the README, and `--oneline` prints SUCCESS.
- Fix: return a joined error if any item failed, and make `createInvite` return its error.

**6. [CONFIRMED] ews/ews_client.go:24 with exportmessages.go:180 - `ews exportmessages` cannot export messages above roughly 3 MB.**
- Spec: ews.md: "fetches the raw MIME content of each match … and writes it as a `.eml` file". No size limit is documented.
- Responses are cut at 4 MiB, so larger base64 MIME fails XML parsing. The item is skipped, the error goes only to the log, and the exit code is 0. fetchraw.go raises the cap to 64 MiB for this reason.
- Fix: set `maxBody = fetchMaxBody` here and report truncation explicitly.

**7. [CONFIRMED] ews/autodiscover_api.go:114 - the documented `autodiscover` commands always fail.**
- Spec: ews.md Quick Start: `gomailtest ews autodiscover --host mail.example.com --username user@example.com`.
- CLI validation accepts this, then `PrepareConfig` (rawapi.go:67) returns "ews: 'password' is required" before any request.
- Fix: add credentials to the examples and check them in `validateConfiguration`, or allow an anonymous request.

**8. [CONFIRMED] gmail/auth.go:139 - the cached OAuth token is reused whatever scope or mailbox it was issued for.**
- Spec: gmail.md: "Scopes default **per action**" and "Opens a browser once; caches the token".
- Input: `gmail testauth --oauth …` caches a `gmail.readonly` token. `gmail sendmail --oauth …` then reuses it and gets 403 until the file is deleted by hand. A different `--mailbox` silently uses the first account.
- Fix: store scopes and mailbox with the token and re-authorize when they do not cover the request.

**9. listfolders returns wrong or incomplete data on two protocols.**
- Spec: actions/listfolders.md: Gmail "name, type, total, unread | all labels"; msgraph "top-level folders".
- [CONFIRMED] gmail/handlers.go:232: the SDK documents that `labels.list` returns no counts, so total and unread always show 0. Fix: call `Labels.Get` per label.
- [PLAUSIBLE] msgraph/handlers.go:597: no `$top` and `@odata.nextLink` is ignored, so only the first page is listed. The page size of 10 is from my knowledge of Graph, not checked. Fix: follow `nextLink`.

**10. [CONFIRMED] ews/exportmessages.go:75 and nearly all EWS actions - a missing result log causes a nil-pointer panic.**
- Spec: ews.md: "`--logformat` | `csv`, `json`". cmd.go only warns "Could not initialize file logging" and continues.
- Input: `ews testconnect --logformat xml`, or an unwritable temp directory. `csvLogger` is nil and `csvLogger.ShouldWriteHeader()` panics. Only `sendmail` and `draft` guard against nil.
- Fix: use the nil-safe `logger.Results`, as msgraph and gmail do, and validate `--logformat`.

**11. [CONFIRMED] ews/sendmail.go:239 and soap_bodies.go:57,75,99 - ews.md is wrong about Sent Items and search scope.**
- Spec: "`MessageDisposition="SendAndSaveCopy"` (the sent message is saved to Sent Items)". The code uses `SendOnly` unless `--save-to-sent` is given.
- Spec: "Searches the Inbox". The code searches `allitems`, as actions/exportmessages.md says. A user relying on ews.md would run `deletemessages --subject Invoice` and also delete from other folders.
- Fix: correct ews.md.

**12. [PLAUSIBLE] ews/sendmail.go:250 - custom headers are probably rejected by Exchange.**
- Spec: ews.md: "`--messageid` and `--messageidsuffix` set an `X-Message-ID` custom header".
- They are sent as `InternetMessageHeaders`, placed before `Attachments`. As I recall the EWS schema, that property is read-only and comes after `Attachments`. The default `static` body also adds headers, so a plain `ews sendmail` would be affected.
- Unverified: needs a real Exchange server; the repo has no evidence either way.
- Fix: use `ExtendedProperty` with `DistinguishedPropertySetId="InternetHeaders"`, after `Attachments`.

**Confirmed, but beyond the 12-finding cap**
- `MSGRAPHVIEWTYPE` (actions/getschedule.md) is never bound in msgraph/config.go, so it is ignored.
- ews.md says `--item-id` is "obtainable from `getevents`", but getevents.go:130 prints it only with `--quiet`.
- gmail/utils.go:161 does not retry a 403 `rateLimitExceeded`, though gmail.md says throttling is retried; :141 reports it as "access denied". `gmailVerdict` already recognises it.

**Coverage**
- Read: all non-test Go files in the three packages, except the first 45-70 lines of the config.go files, the `cert_stub.go` stub, and the end of gmail/testconnect.go.
- Read: the three protocol docs, all docs/actions pages except teststarttls.md, docs/queue.md, docs/config-file.md, and both migration plans.
- Read in part: shared helpers (quiet, send, retry, export, email, timeslot, bootstrap) and queue/cli.go. ChangeLog, README and earlier reviews were only searched; no still-open earlier finding was identified in this area.
- Not read: package tests, `internal/serve`, the queue worker and store, wikicontent, apps/.

### Spec 4: Applications

Paths are under `apps/`. READMEs are those of the app concerned.

1. **[CONFIRMED] DMARCanalyzer/internal/cli/collect.go:336,348 - Collected .eml files from different mailboxes overwrite each other.**
   - Spec: "save them as `*.eml`" (README); `emlName` comment: "collision-safe file name".
   - The path is `<protocol>/<month>/<key-hash>.eml`, with no source in it. IMAP keys are only `<uidvalidity>:<uid>`; POP3 UIDLs can be `1`, `2`.
   - Two folders or accounts with equal keys in one month: the second message truncates the first. With `--delete-after` on IMAP/POP3, the original is then gone from both places.
   - Fix: include the source ID or a mailbox/folder hash in the path.

2. **[CONFIRMED] collect.go:399 - Partial runs advance `last_collect_at`, so mail is skipped permanently.**
   - Spec: "Default: previous successful run − `--overlap`"; `--max`: "Download at most N messages".
   - First run `--max 100` over 500 messages on IMAP, Graph or EWS (oldest first) stores 100. The next run starts at now−2d, so the messages in between are never collected.
   - `--subject`, `--query`, `--until` and a short `--since` have the same effect.
   - Fix: advance only after a complete, unfiltered run, or to the last contiguous received time.

3. **[CONFIRMED] DMARCanalyzer/internal/dmarc/parse.go:167, extract/archive.go:29 - The size limits do not bound memory.**
   - Spec: "Safety limits … 100 MB decompressed per report"; package comment: "guard against decompression bombs".
   - Measured with a copy of the record struct: 10 MB of `<record/>` (20 KB gzipped) took 1.1 GB of process memory in XML decoding alone. At 100 MB, about 200 KB gzipped, that extrapolates to roughly 11 GB. `normalize` then adds a second copy and one warning per record.
   - One mail can kill `collect`. The key is already recorded as fetched, so `collect` skips it later, but `extract` over the directory crashes on it every time.
   - Fix: stream records with a count cap, cap warnings, lower the XML limit, and cap total bytes per message.

4. **[CONFIRMED] parse.go:184,223 - Unbounded counts and timestamps from one report break later commands.**
   - Spec: `--format json`; `db stats`.
   - An epoch in milliseconds (a plausible reporter bug) gives year ~55,000, with only a debug-level warning. `report --format json` then fails: "year outside of range [0,9999]" (reproduced with the standard library). `--out` has already truncated the old file, and `--last` does not exclude future dates.
   - Two counts near MaxInt64 make `SUM(count)` (store/queries.go:46) overflow, so `db stats` errors, and report totals wrap.
   - Fix: reject implausible dates and counts in `normalize`; render before truncating the output.

5. **[CONFIRMED] TestMailFlow/internal/engine/engine.go:265,348 - Seen keys ignore the folder, which can give a false "lost".**
   - Spec: "messages already examined are never downloaded twice"; `check.folder` is set per flow.
   - Checks are grouped by endpoint and folder, but `seen_keys` uses the endpoint only. Two flows on one IMAP endpoint checking different folders with equal UIDVALIDITY and UID: the second probe is skipped as seen, reported lost, and raises event 300.
   - Fix: include the folder in the seen key.

6. **[CONFIRMED] DMARCanalyzer/internal/cli/report.go:89 - `--tz` fails in the Windows build.**
   - Spec: "`--tz` IANA time zone"; the flag help suggests `Europe/Warsaw`.
   - The binary does not link `time/tzdata` (checked with `go list -deps`; warmingup does) and is built with `-trimpath`. Windows has no zoneinfo files, so without Go's ZONEINFO/GOROOT any zone but UTC/Local gives "unknown time zone". Traced, not run.
   - Fix: import `time/tzdata` in main.go.

7. **[CONFIRMED] warmingup/internal/engine/engine.go:197 - Planned slots ignore a changed campaign window.**
   - Spec: "Nothing is sent outside"; "Changes apply after a restart".
   - The window is checked only in `planDay`. Set `campaign.end` to a past time and restart: today's pending slots are still sent.
   - Fix: check Start/End in `sendDue` and close slots outside the window.

8. **[CONFIRMED] DMARCanalyzer report.go:74 - `run ews --domain` collides with the NTLM domain flag.**
   - Spec: "All authentication and connection flags are those of `gomailtest <protocol>`".
   - The report's string-slice `domain` shadows the EWS string flag. `run ews --domain CONTOSO` filters the report on "CONTOSO" and passes an empty NTLM domain. `--domain example.com` also overrides `EWSDOMAIN` with an empty value. `collect ews` is unaffected.
   - Fix: rename one flag for `run`.

9. **[CONFIRMED] collect.go:324,383-389 - Failed server deletions are never retried and can be reported as done.**
   - Spec: "Delete the server copy only for messages whose aggregate report was stored"; POP3 "committed on `QUIT`".
   - After a failed delete, `SkipKey` hides the message from every later run, so it stays on the server. If POP3 `QUIT` fails, rows are already marked deleted, "Deleted on server: N" is printed and the exit code is 0.
   - Fix: retry stored messages with `deleted_at` NULL; mark POP3 deletions after Close.

10. **[CONFIRMED path, narrow window] warmingup engine.go:87,232,310 and TestMailFlow engine.go:84,164 - Stopping during a submission records a sent message as failed.**
    - Spec: "Content already sent is not sent again" (warmingup); "pending probes survive a restart" (TestMailFlow).
    - The result is written with the cancelled context, so the write fails. On restart, Init records `send_failed` ("interrupted before the message was submitted").
    - warmingup: the slot is still pending, so within 15 minutes another message goes out, one above plan, and the content may repeat. TestMailFlow: `status` returns 2 and `/healthz` 503 until a newer probe finishes.
    - Fix: write the outcome with `context.WithoutCancel` and claim the slot before sending.

11. **[CONFIRMED] TestMailFlow engine.go:142,479 - More probes can be sent than `interval` implies.**
    - Spec: "`interval`: Time between probes".
    - Every start sends all flows at once, whatever the last probe time, so each restart adds a round.
    - Transient errors, including a timeout after DATA, are resubmitted up to 2 more times; Graph endpoints also retry inside each attempt (default 3). The README does not mention this.
    - Fix: seed `nextSend` from the last stored probe; do not retry once the message was offered.

12. **[CONFIRMED] TestMailFlow engine.go:262 - POP3 usually misses probes that arrive after being reported lost.**
    - Spec: late = "or found after it had been reported lost".
    - The fetch window starts at the oldest pending probe −15 min, and POP3 filters on the `Date` header (send time). At default timings, a probe arriving 60 min late, after newer ones resolved, stays `lost` and `delete: true` never removes it.
    - Fix: extend the window for recently lost probes.

**Minor, not counted:** `mdEscape` (DMARC render.go:253) leaves `![](url)` and backslashes unescaped, although the README says content is "escaped in every format".

**Earlier HybridTest findings still open**
- `2026_12_15_hybridtest`: 1.1 (another busy block passes free/busy), 1.2 (duplicate roles), 1.3 (no Junk lookup for IMAP/Gmail).
- `2026_12_15`: 1.1 (attendee delete sends a decline), 1.2 (±1 h search window), 1.3 (X.500 attendee), 2.1, 2.2, 2.4.
- I found no new HybridTest issues.

**Read completely:** non-test Go of all four apps except the files below; the app READMEs, USAGE.md, the listed example configs, the 4.4.0 plan and ChangeLog 4.4.0; `common/{fetch,probe,retry}`; `smtp/sendraw.go`; IMAP, POP3 and EWS `fetchraw.go`.

**Partly read:** Graph and Gmail `fetchraw.go`, Graph `sendraw.go`, EWS `calendar.go`; other ChangeLog 4.x files by keyword only.

**Not read:** `TestMailFlow/internal/report/render.go`, `winacl_other.go`, `common/probe/exchange.go`, `common/{svc,eventlog,endpoint,wikicontent}`, IMAP/JMAP mailbox sessions, most test files.

No tests were run. The repo is unchanged; my throwaway program was in the scratchpad and is deleted.
