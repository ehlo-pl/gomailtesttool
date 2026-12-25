# Code Review Results - gomailtesttool

**Scope:** All of `apps/HybridTest` (config, CLI, backend, discovery, access, mail flow, free/busy, meetings, reports), plus the protocol calls that decide a result or move a credential. Review date 2026-12-15. The meetings-suite findings from [CODE_REVIEW_AND_IMPROVEMENTS_2026_12_15.md](CODE_REVIEW_AND_IMPROVEMENTS_2026_12_15.md) are not repeated in full; section 4 points at them.
**Method:** Traced each suite from the YAML plan to the protocol call and back to the status that `results.json` / the exit code would record. Checked where passwords, tokens and TLS settings go. No source code was changed.

## 1. Logic findings

### 1.1 Medium: Free/busy passes when a different appointment occupies the slot

- **Location:** `apps/HybridTest/internal/suite/freebusy.go:182-216`; slot placement `freebusy.go:81` and `internal/config/config.go:92-95`.
- **Issue:** The seed is created, then any non-free event overlapping that slot counts. When the subject is visible and equals the seed, that event is preferred. When the subject is visible and is **someone else's**, the test still ends **Pass** and only appends "subject shown as …". When the subject is hidden (`AvailabilityOnly`, the usual cross-premises answer), the first overlapping event wins: another **busy** block is a pass, and a **tentative** block that happens to be listed first is a fail ("expected busy") even if the seed itself is busy. The default slot is the next full hour plus 26h. Started at 09:17 UTC that is 12:00 UTC the next day (`suite_test.go` locks this in), so the slot sits in working hours. An all-day event, a leftover appointment, or a second run in the same hour satisfies "the slot is Busy" without the seed being the event Exchange published.
- **Impact:** Exit code 0 for a hybrid whose free/busy path did not return the seed. The report text mentions the other subject only when Exchange included one. CI that keys off the exit code stays green.
- **Recommendation:** If a subject is present and it is not the seed, fail. If no subject matches the seed, keep the busy check, and record every overlapping event in the evidence. Place the default slot at a time a test mailbox is unlikely to be busy (for example next UTC day at 01:30), and keep meetings off that window when both offsets are changed.

### 1.2 Medium: The same endpoint in two roles produces duplicate test IDs

- **Location:** `apps/HybridTest/internal/config/config.go:234-242` and `307-329`; IDs in `suite/access.go:17`, `suite/mailflow.go:42`.
- **Issue:** `onprem`, `cloud` and `external` each check for a repeated name inside that list only. `external` is allowed to be `ews` or `msgraph`, so the same endpoint can sit in `onprem` and `external`, or in `cloud` and `external`. Test IDs are `access.<name>` and `mailflow.<from>-to-<to>`. The cross route `mailflow.op1-to-cl1` and the outbound route to that same mailbox listed again as external share one ID. Both routes run. One is judged with `AuthAs`, the other is not. `Runner.Run` keeps a single map entry per ID.
- **Impact:** `results.json` and JUnit contain two cases with the same name and different outcomes. A pipeline that displays one row per name hides one of them. A cloud mailbox added under `external` by mistake turns the hybrid mail-flow result into two indistinguishable tests.
- **Recommendation:** Reject an endpoint that appears in more than one of `onprem`, `cloud` and `external`.

### 1.3 Medium: Internet mail is never looked up in Junk

- **Location:** `apps/HybridTest/internal/suite/mailflow.go:99-103` and `239-241`; pass line in `apps/HybridTest/README.md` (mail flow row: Inbox and Junk Email).
- **Issue:** Junk is queried only when the target protocol is `ews` or `msgraph` (`inbox`, then `junkemail`). IMAP, POP3 and Gmail targets are fetched with an empty folder, which is the inbox. `expect.not_junk` never sees those messages.
- **Impact:** An Internet probe that landed in Spam is reported as "probe not delivered within 15m". That is the same text as a message that was lost, so the outbound tests (M3) blame transport when the message was filtered. The README describes a Junk check for the mail-flow suite as a whole.
- **Recommendation:** For IMAP and Gmail, also search the junk folder the protocol session already knows how to resolve (`\Junk` / Gmail Spam). Say explicitly in the report when the target has no junk folder (POP3).

## 2. Security findings

### 2.1 Medium: Office 365 Autodiscover inherits the on-premises `skipverify` flag

- **Location:** `internal/protocols/ews/autodiscover_api.go:156-170` (`cfg := *config`, then `NewEWSClient`); TLS setup `internal/protocols/ews/ews_client.go:273-277`; caller `apps/HybridTest/internal/suite/discovery.go:105-114`. `PrepareConfig` (`internal/protocols/ews/rawapi.go:19-22`) is documented to print nothing, so `hybridtest validate` never shows the banner that `validateConfiguration` prints for the main CLI.
- **Issue:** The anonymous Autodiscover v2 request to `discovery.cloud_host` (default `outlook.office365.com`) is built from a copy of the on-premises EWS config. The copy keeps `SkipVerify`, the proxy and the TLS floor. It does not add the on-premises `Authorization` header, so the mailbox password is not sent to Office 365. Certificate verification is. `discovery.cloud` then passes on any non-empty `Url` in the JSON. It does not require `https` or a host under the configured name.
- **Impact:** `skipverify: true` is the normal way to talk to an on-premises server with a private CA. That same flag makes the cloud lookup accept a forged certificate. A network attacker can return an EWS URL of their choosing and `discovery.cloud.*` passes. `validate` lists `skipverify=true` as one more setting and does not warn. The same quiet path allows EWS on port 80: `NewEWSClient` switches the scheme to `http`, and Basic or NTLM credentials are then sent in clear.
- **Recommendation:** Force `SkipVerify: false` on the Autodiscover v2 client, and pass only if the returned URL is `https` and its host is the configured cloud host (or a known Office 365 autodiscover host). In `hybridtest validate`, print a warning when any endpoint sets `skipverify`, and reject `ews` with port 80.

### 2.2 Medium: Inbound SMTP can authenticate without TLS

- **Location:** `internal/protocols/smtp/sendraw.go:71-79` and `120-150`; hybridtest caller `apps/HybridTest/internal/suite/mailflow.go:66-70` and `backend.go:217-218`. `backend.Check` for `smtp` (`backend.go:150-159`) checks the host and does not look at `starttls`, `no-starttls` or `smtps`.
- **Issue:** On ports 25 and 587 the sender tries STARTTLS when the server advertises it. If the advertisement is absent, or the endpoint sets `no-starttls`, and the endpoint has a username and password, `AUTH` runs on the plaintext session. Stripping the STARTTLS capability is enough. The password is the external submission account used for Internet → organization probes.
- **Impact:** Anyone on the path to that SMTP server learns the submission password and can send further mail as that account. This is the same fail-open behavior already reported for the shared SMTP client on 2026-10-08. `hybridtest` is a new caller and its own `Check` does not close it.
- **Recommendation:** In the hybridtest SMTP check, reject `no-starttls` when a password or token is set, and require `smtps` or an advertised STARTTLS before `AUTH`. The shared sender should fail closed the same way unless the operator opts in with an explicit flag that `validate` prints.

### 2.3 What was checked and holds

- Report files are created with mode `0600` (`report.go:235`). HTML is rendered with `html/template`, and JUnit with `encoding/xml`, so a mailbox subject or an error string cannot break out of the page or the XML.
- `validate` prints endpoints through `MaskedSettings`. `password`, `secret`, `pfxpass`, `bearertoken` and `accesstoken` are masked. Delegated Graph auth and interactive Gmail OAuth are rejected.
- Autodiscover v2 puts the redirect target through `url.PathEscape` and keeps the host on `discovery.cloud_host`. The redirect cannot move the request to another host. The SOAP Autodiscover email is XML-escaped.
- IMAP delete uses UIDs and refuses to delete if `UIDVALIDITY` changed, so deleting a probe during fetch does not target a different message.
- Probe identity is a 128-bit token. A message already in the mailbox does not satisfy a new route unless it carries that token.

## 3. Meetings suite (already filed)

The 2026-12-15 meetings review still applies to this tree. The three items that change a result or the evidence left in the mailboxes:

1. Deleting the attendee's copy sends the organizer a decline (`SendMeetingCancellations="SendToAllAndSaveCopy"` / Graph delete), and that delete runs even after a "response not tracked" failure.
2. A meeting shifted by about two hours or more is reported as "invitation did not appear", not as a time warning.
3. `pickAttendee` keeps the first SMTP row. An Accept stored only on a second, X.500 address is ignored until timeout.

## 4. Prioritized backlog

Score = (Impact + Risk) × (6 − Effort), each 1–5. Meetings items keep the scores from the earlier report.

| # | Item | Impact | Risk | Effort | Score |
|---|------|--------|------|--------|-------|
| 1 | Silent attendee delete; only the organizer sends a cancellation (meetings 1.1) | 4 | 5 | 2 | 36 |
| 2 | Do not let Autodiscover v2 inherit `skipverify`; warn in `validate`; reject EWS on port 80 (2.1) | 3 | 4 | 1 | 35 |
| 3 | Fail closed when SMTP would authenticate without TLS (2.2) | 4 | 3 | 2 | 28 |
| 4 | Wider meeting search; WARN on a shifted time (meetings 1.2) | 4 | 3 | 2 | 28 |
| 5 | Fail free/busy when the visible subject is not the seed; do not treat any busy block as the seed (1.1) | 4 | 3 | 2 | 28 |
| 6 | Reject an endpoint listed in two mailbox roles (1.2) | 3 | 2 | 1 | 25 |
| 7 | Search Junk for IMAP and Gmail targets (1.3) | 3 | 3 | 2 | 24 |
| 8 | Honor an accepted X.500 attendee row (meetings 1.3) | 3 | 3 | 2 | 24 |

## 5. Validation

- `go test ./apps/HybridTest/... -count=1 -timeout 120s`: `backend`, `cli`, `config`, `report` and `suite` passed. `cmd/hybridtest` has no tests. These tests do not cover a wrong free/busy subject, an endpoint listed twice, junk on IMAP, `skipverify` on Autodiscover v2, or SMTP AUTH without STARTTLS.
- No source code was changed.

## 6. Summary

The suites follow the black-box matrix: discovery, logon, probes, a seeded free/busy slot, and a meeting that must be accepted. Secrets are masked on `validate`, and the HTML and JUnit writers escape their text. The results to fix before trusting a green run are: free/busy treating some other busy block as the seed, Autodiscover v2 skipping certificate checks whenever the on-premises mailbox does, and inbound SMTP that will still send a password when STARTTLS is missing. Duplicate mailbox roles make two different mail tests share one ID, and Internet probes are not looked up in Junk. The meetings cleanup, time window and X.500 attendee bugs from the earlier review are still open. No source code was changed.
