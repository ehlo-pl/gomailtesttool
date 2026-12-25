# Code Review Results - gomailtesttool (whole tree)

**Scope:** The repository outside a single app: `cmd/`, `internal/`, `apps/` other than the HybridTest-only notes already filed, `.github/workflows/build.yml`, and the security docs those paths implement. Review date 2026-12-15, tree at the detached HEAD used for the HybridTest reviews (unreleased 4.4.0 on top of the 4.3 line). Focus is logic and security. HybridTest suite bugs stay in [CODE_REVIEW_AND_IMPROVEMENTS_2026_12_15.md](CODE_REVIEW_AND_IMPROVEMENTS_2026_12_15.md) and [CODE_REVIEW_AND_IMPROVEMENTS_2026_12_15_hybridtest.md](CODE_REVIEW_AND_IMPROVEMENTS_2026_12_15_hybridtest.md). This report restates a shared bug only when the code lives under `internal/` and also affects the CLI.
**Method:** Re-checked every finding in the 2026-10-08 full review against the current tree. Traced where mailbox credentials are attached to a connection (SMTP, IMAP, POP3, JMAP, EWS, Autodiscover v2, `serve`). Confirmed the EWS path rewrite with `url.Parse`, and rechecked `time.Parse` against the fractional timestamps called out in the meetings review. No dependency advisory scan and no live network test.

## 0. Status of the 2026-10-08 findings

| Oct item | Current tree |
|---|---|
| 1.1 World-readable exports | Closed. `internal/common/export/export.go` creates the directory at `0700` and writes files at `0600`, then `Chmod`s both. Protocol exporters go through that helper or `os.WriteFile(..., 0600)`. |
| 1.2 Serve has no TLS | Closed as a code defect. The listener is still plain `ListenAndServe`, and that is now the documented contract: `SECURITY.md` and `docs/protocols/serve.md` require a TLS-terminating proxy or an encrypted tunnel for any non-loopback bind, and the default listen address is `127.0.0.1`. |
| 1.3 API key in process arguments | Closed. The serve guide prefers `SERVE_API_KEY` and warns that `--api-key` is visible to process listings. |
| 1.4 SMTP AUTH without TLS | Still open. See 1.1 below. IMAP and POP3 are the same class and were not in the October review. |
| 1.5 Tag name interpolated into the release shell | Closed. The ZIP step passes the tag as `TAG_NAME` and the script uses `$TAG_NAME`. Workflow `permissions` are `contents: read`; `contents: write` is only on the `release` job. `${{ github.ref_name }}` remains in the release-notes body, which is text for `action-gh-release`, not a shell script. |
| 2.1 Security policy vs `serve` | Closed. `SECURITY.md` describes the serve trust boundary, the plaintext listener, and the reverse-proxy requirement. |
| 2.2 `GET /` sample omitted MCP | Closed. `docs/protocols/serve.md` includes `POST /mcp`. |
| 2.3 Build doc said Go 1.24 | Closed. `docs/BUILD.md` says Go 1.25 or later, matching `go.mod`. |

## 1. Security findings

### 1.1 Major: Mailbox passwords are sent without TLS unless the operator forces encryption

- **Location:** SMTP `internal/protocols/smtp/sendraw.go:54-80` and `143-150`, `internal/protocols/smtp/sendmail.go:131-179` and `183-229`. IMAP `internal/protocols/imap/imap_client.go:86-100`, `internal/protocols/imap/config.go:76-80` (default port 143), `internal/protocols/imap/testauth.go:55-79`. POP3 `internal/protocols/pop3/testauth.go:46-88` (STLS only when `StartTLS` is already set).
- **Issue:** SMTP tries STARTTLS on ports 25, 587, 2525, 2526, and 1025, and when authenticating if AUTH is missing from the plaintext EHLO. If STARTTLS is not advertised, and `--starttls` was not forced, AUTH still runs. An on-path strip of the STARTTLS capability is enough. `--no-starttls` is the explicit form of the same path. IMAP never upgrades on its own: `Connect` uses `DialInsecure` unless `--imaps` or `--starttls` is set, then `testauth` logs in. POP3 sends USER/PASS or XOAUTH2 on the plaintext session unless `--pop3s` or `--starttls` is set. Neither IMAP nor POP3 prints a warning. EWS is the same class on an operator-chosen port: `NewEWSClient` uses `http` when `Port == 80` and still attaches Basic or NTLM (`internal/protocols/ews/ews_client.go:121-124`, `261-270`).
- **Impact:** A password or bearer token for SMTP, IMAP, or POP3 can be read on the path to the server. The SMTP case is the one already filed in October; it is unchanged, and the quiet sender used by testmailflow and hybridtest takes the same branch. IMAP and POP3 do not even attempt the upgrade on their default cleartext ports.
- **Recommendation:** Refuse password and token authentication when the connection has no TLS, unless the operator passes an explicit insecure-auth flag that prints a warning. For IMAP and POP3, opportunistic STARTTLS (with that same refusal when it is absent) matches what SMTP already tries to do.

### 1.2 Medium: An EWS path can move the authenticated request onto another host

- **Location:** `internal/protocols/ews/ews_client.go:121-128` (URL assembly), `261-270` (`applyAuth`), `274-278` (`buildTLSConfig` does not set `ServerName`). Paths are taken as strings in `internal/protocols/ews/config.go:254-261` and are not checked in `validateConfiguration`.
- **Issue:** The endpoint is `scheme://host:port` plus `EWSPath` or `AutodiscoverPath`, with no check that the path starts with `/` or that it contains no `@`. `url.Parse("https://mail.example.com:443@evil.example/EWS/Exchange.asmx")` yields host `evil.example`, userinfo `mail.example.com:443`, path `/EWS/Exchange.asmx`. `applyAuth` then sets Basic, NTLM, or Bearer on that request. TLS verification follows the URL host, because `ServerName` is left empty, so a certificate valid for the other host is accepted.
- **Impact:** A config, flag, or env value for `--ewspath` / `--autodiscoverpath` that rewrites the authority sends the mailbox password or token to that host. The remote `serve` caller cannot set the path; the value comes from the process config. A shared or copied config is enough.
- **Recommendation:** Require both paths to be a single path segment sequence: start with `/`, reject `@`, whitespace, and a scheme. Pin TLS `ServerName` to the configured host.

### 1.3 Medium: JMAP `--host` accepts an `http://` URL and sends credentials on it

- **Location:** `internal/protocols/jmap/config.go:280-283` (host is required, not passed through `ValidateHostname`); `internal/protocols/jmap/jmap_client.go:67-77`; `internal/jmap/protocol/session.go:14-21`; `internal/protocols/jmap/jmap_client.go:131-151`.
- **Issue:** Other protocol commands reject a host that is not a DNS name or an IP address. JMAP does not. `DiscoveryURL` leaves a value that already starts with `http://` or `https://` unchanged, and `addAuth` attaches `Authorization: Bearer` or Basic auth to that URL. There is no warning when the scheme is `http`.
- **Impact:** `gomailtest jmap testauth --host http://mail.example --password ...` (or a bearer token) sends the secret in cleartext. A host of `https://other.example` is the operator choosing a server; the cleartext scheme is the part that does not match the hostname validation used everywhere else.
- **Recommendation:** Validate `--host` as a hostname, always use `https`, and require a separate flag before any cleartext JMAP base URL.

### 1.4 Medium: Autodiscover v2 inherits `skipverify` for `outlook.office365.com`

- **Location:** `internal/protocols/ews/autodiscover_api.go:146-162`. The TLS config is `internal/protocols/ews/ews_client.go:274-278`. Also filed against HybridTest in the 2026-12-15 hybridtest review (section 2.1); the same function serves `gomailtest ews autodiscover`.
- **Issue:** `AutodiscoverV2` copies the on-premises config and only forces `AuthMethod` to Basic, so the anonymous GET does not send the on-premises password. `SkipVerify`, the proxy, and the TLS floor are copied. `PrepareConfig` does not print the skip-verify banner that `validateConfiguration` prints for a normal EWS command. The cloud host defaults to `outlook.office365.com`.
- **Impact:** A lab mailbox configured with `--skipverify` for a private on-premises certificate also disables verification of the Exchange Online Autodiscover response. An on-path attacker can substitute the EWS URL that discovery and the CLI then treat as the cloud endpoint.
- **Recommendation:** Dial the well-known cloud host with verification on. If a TLS-intercepting proxy must see that hop, require a separate flag. Print the existing banner when that flag is set.

## 2. Smaller findings

### 2.1 Minor: `serve` returns the backend error text to the caller

- **Location:** `internal/serve/send.go:127-129`, `177-179`, `236-238`, `298-300`.
- **Issue:** A failed SMTP, Graph, EWS, or Gmail send becomes HTTP 500 (or an MCP tool error) whose message is `err.Error()`. That string is the server reply, a SOAP fault, or a client error, not a fixed code.
- **Impact:** A caller who already has the API key, and can therefore send mail as the configured account, also learns internal hostnames, mailbox paths, and protocol faults. The key holder is inside the trust boundary `SECURITY.md` describes, so this is exposure inside that boundary, not a bypass.
- **Recommendation:** Log the full error on the server and return a short status to the client.

## 3. What was checked and holds

- EWS SOAP bodies that include item ids, folder ids, subjects, recipients, and MIME send the id or text through `xmlEscape`. `DeleteItem` in `calendar.go` escapes the id. The quiet fetch date filter formats a `time.Time`, not a caller string.
- Graph message search still rejects quote characters and OData operator words in a Message-ID before the filter is built, and doubles single quotes in the subject search.
- Autodiscover `RedirectUrl` is printed and not requested. `RedirectAddress` is sent only to `outlook.office365.com`, with the address in the path via `url.PathEscape`. The v2 request does not call `applyAuth`.
- The quiet IMAP fetch session refuses a delete when `UIDVALIDITY` changed. POP3 deletes in that session are by UIDL, not by a stale message number stored across connections.
- Gmail's browser login listens on `127.0.0.1` and checks the OAuth `state` before accepting a code. The token file is created at `0600`.
- `serve` requires a non-empty API key, compares it with `subtle.ConstantTimeCompare`, and puts `/mcp` behind that check. `GET /` and `GET /health` stay unauthenticated, as documented. EWS and Gmail send handlers cap the body at 1 MB, reject a bad address, and do not take attachment paths from the request.
- Probe tokens are 16 random bytes. Export directories and report files are owner-only on Unix. `endpoint.Viper` deep-copies the settings map it hands to viper.

## 4. Correction to the meetings review

Section 2.3 of [CODE_REVIEW_AND_IMPROVEMENTS_2026_12_15.md](CODE_REVIEW_AND_IMPROVEMENTS_2026_12_15.md) said `parseFlexibleTime` rejects a fractional second such as `2026-12-15T10:00:00.000Z`. That does not hold on Go 1.25: `time.Parse` accepts a fractional second even when the layout omits it, and both `time.RFC3339` and `2006-01-02T15:04:05` accept the forms that section named. The section is marked withdrawn and dropped from that backlog. Items are still skipped when both layouts fail, and `FindCalendarItems` still returns success in that case; no realistic Exchange or Graph timestamp tried here hits that path.

## 5. Prioritized backlog

Score = (Impact + Risk) × (6 − Effort), each 1–5.

| # | Item | Impact | Risk | Effort | Score |
|---|------|--------|------|--------|-------|
| 1 | Refuse mailbox AUTH without TLS; IMAP and POP3 included (1.1) | 5 | 5 | 2 | 40 |
| 2 | Do not inherit `skipverify` for Autodiscover v2 (1.4) | 4 | 3 | 1 | 35 |
| 3 | Reject an `http://` JMAP host (1.3) | 4 | 3 | 1 | 35 |
| 4 | Validate EWS paths and pin TLS `ServerName` to `--host` (1.2) | 4 | 3 | 2 | 28 |
| 5 | Stop returning raw backend errors from `serve` (2.1) | 2 | 2 | 1 | 20 |

Item 1 is the October SMTP finding, still open, now also the default IMAP and POP3 login. HybridTest free/busy, duplicate mailbox roles, Junk lookup, and the meetings cleanup stay on the hybridtest backlog; they are not rescored here.

## 6. Validation

- `url.Parse("https://mail.example.com:443@evil.example/EWS/Exchange.asmx")` returns host `evil.example` and userinfo `mail.example.com:443`.
- `time.Parse(time.RFC3339, "2026-12-15T10:00:00.000Z")` and `time.Parse(time.RFC3339, "2026-12-15T10:00:00.0000000Z")` succeed. `time.Parse("2006-01-02T15:04:05", "2026-12-15T10:00:00.0000000")` succeeds. This is the recheck behind section 4.
- `go test ./apps/HybridTest/...` was already run for the hybridtest review (exit 0). This pass did not re-run the full module tests.
- No product source was changed. The meetings report was updated only to withdraw section 2.3.

## 7. Summary

The October export, workflow, policy, and serve-documentation findings are fixed or explicitly documented. What remains is credential transport. SMTP still authenticates when STARTTLS is missing, and IMAP and POP3 authenticate in cleartext unless the operator asked for TLS. An EWS path can retarget that authenticated request onto another host, JMAP will send a password to an `http://` host, and Autodiscover v2 will skip certificate checks for Office 365 whenever the on-premises client was told to skip them. `serve` is in better shape than in October: loopback by default, API key required, MCP behind that key, and the plaintext listener called out as something that must sit behind TLS. No product source was changed.
