# EWS Protocol — gomailtest

Exchange Web Services (EWS) connectivity, TLS diagnostics, authentication testing, folder access, and Autodiscover resolution for on-premises Exchange Server.

## Quick Start

```powershell
# Test basic EWS connectivity (no credentials required)
gomailtest ews testconnect --host mail.example.com

# Test NTLM authentication
gomailtest ews testauth --host mail.example.com \
    --username "DOMAIN\user" --password "secret"

# Test Basic authentication
gomailtest ews testauth --host mail.example.com \
    --username user@example.com --password "secret" --authmethod Basic

# Test Bearer (OAuth2) authentication
gomailtest ews testauth --host mail.example.com \
    --username user@example.com --accesstoken "eyJ0..."

# Get Inbox folder properties
gomailtest ews getfolder --host mail.example.com \
    --username "DOMAIN\user" --password "secret"

# Run Autodiscover for a mailbox
gomailtest ews autodiscover --host mail.example.com \
    --username user@example.com

# Test Free/Busy availability for a mailbox
gomailtest ews freebusy --host mail.example.com \
    --username "CORP\serviceaccount" --password "secret" \
    --mailbox target@example.com \
    --start "2026-08-01T08:00:00Z" --end "2026-08-01T17:00:00Z"
```

## Actions

Common actions, compared across protocols: [testconnect](../actions/testconnect.md), [testauth](../actions/testauth.md), [sendmail](../actions/sendmail.md), [draft](../actions/draft.md), [listfolders](../actions/listfolders.md), [listmail](../actions/listmail.md), [exportmessages](../actions/exportmessages.md), [deletemessages](../actions/deletemessages.md), [getevents](../actions/getevents.md), [sendinvite](../actions/sendinvite.md), [respondmeeting](../actions/respondmeeting.md), [getschedule](../actions/getschedule.md), [findtimeslot](../actions/findtimeslot.md).

### testconnect — HTTP/TLS Connectivity

Probes the EWS endpoint over HTTPS. No credentials are required — an HTTP 401 Unauthorized response confirms the server is alive and EWS is enabled. Reports TLS version, cipher suite, and certificate details.

```powershell
# Default port 443
gomailtest ews testconnect --host mail.example.com

# Custom port
gomailtest ews testconnect --host mail.example.com --port 8443

# Skip TLS certificate verification (self-signed certs)
gomailtest ews testconnect --host mail.example.com --skipverify

# Custom EWS endpoint path
gomailtest ews testconnect --host mail.example.com \
    --ewspath /EWS/Exchange.asmx

# Verbose output
gomailtest ews testconnect --host mail.example.com --verbose
```

### testauth — Authentication Testing

Authenticates to EWS and verifies credentials by performing a `GetFolder(Inbox)` SOAP call. Supports NTLM, Basic, and Bearer (OAuth2) authentication. Auth method is auto-detected when `--authmethod auto` (default).

**Auto-detection rules:**
- Bearer — when `--accesstoken` is provided
- NTLM — when username contains a backslash (`DOMAIN\user`) or `--domain` is set
- Basic — fallback

```powershell
# NTLM (on-premises Active Directory)
gomailtest ews testauth --host mail.example.com \
    --username "CORP\jsmith" --password "secret"

# NTLM with separate domain flag
gomailtest ews testauth --host mail.example.com \
    --username jsmith --domain CORP --password "secret"

# Basic authentication
gomailtest ews testauth --host mail.example.com \
    --username user@example.com --password "secret" \
    --authmethod Basic

# Bearer (OAuth2)
gomailtest ews testauth --host mail.example.com \
    --username user@example.com --accesstoken "eyJ0..."

# Act as another mailbox (see "Impersonation")
gomailtest ews testauth --host mail.example.com \
    --username "CORP\serviceaccount" --password "secret" \
    --mailbox targetuser@example.com
```

### getfolder — Inbox Folder Properties

Authenticates and retrieves Inbox folder properties: display name, total item count, unread count, and folder ID.

```powershell
# NTLM
gomailtest ews getfolder --host mail.example.com \
    --username "CORP\user" --password "secret"

# Bearer with impersonation
gomailtest ews getfolder --host mail.example.com \
    --username user@example.com --accesstoken "eyJ0..." \
    --mailbox targetuser@example.com
```

### listfolders — List Mail Folders

Retrieves all top-level mail folders via `FindFolder` and displays each folder's display name, total item count, and unread count.

```powershell
gomailtest ews listfolders --host mail.example.com \
    --username "CORP\user" --password "secret"
```

### listmail — List Recent Inbox Messages

Retrieves recent Inbox messages via `FindItem` and displays subject, sender, and received date. Defaults to the 10 most recent messages.

```powershell
gomailtest ews listmail --host mail.example.com \
    --username "CORP\user" --password "secret"

# Custom count
gomailtest ews listmail --host mail.example.com \
    --username "CORP\user" --password "secret" --count 25
```

### autodiscover — Autodiscover SOAP Endpoint

Posts a `GetUserSettings` request to the Autodiscover endpoint and reports the resolved EWS URLs (internal and external), user display name, and Active Directory server. Useful for diagnosing Exchange client configuration issues.

```powershell
# Query Autodiscover for a mailbox
gomailtest ews autodiscover --host mail.example.com \
    --username user@example.com

# Custom Autodiscover path
gomailtest ews autodiscover --host mail.example.com \
    --username user@example.com \
    --autodiscoverpath /autodiscover/autodiscover.svc
```

### getevents — List Calendar Events

Authenticates and lists calendar events in a time window using `FindItem` with a `CalendarView` (recurring meetings are expanded). Defaults to the next 7 days.

```powershell
# Next 7 days (default)
gomailtest ews getevents --host mail.example.com \
    --username "CORP\user" --password "secret"

# Explicit window and count
gomailtest ews getevents --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --start "2026-08-01T00:00:00Z" --end "2026-08-08T00:00:00Z" --count 20
```

### sendinvite — Send a Meeting Invitation

Creates a calendar meeting via `CreateItem` with `SendMeetingInvitations="SendToAllAndSaveCopy"` and invites the `--to` attendees. Requires `--to`, `--start`, and `--end`.

```powershell
gomailtest ews sendinvite --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --to attendee@example.com \
    --subject "Sync meeting" \
    --start "2026-08-01T10:00:00Z" --end "2026-08-01T11:00:00Z"
```

### getschedule — Free/Busy Availability

Retrieves a recipient's merged free/busy view via `GetUserAvailability` (hourly slots, UTC). Defaults to the next 24 hours.

```powershell
gomailtest ews getschedule --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --to targetuser@example.com

# Explicit window
gomailtest ews getschedule --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --to targetuser@example.com \
    --start "2026-08-01T08:00:00Z" --end "2026-08-01T18:00:00Z"
```

Output legend: `0`=Free, `1`=Tentative, `2`=Busy, `3`=Out of Office, `4`=Working Elsewhere.

### findtimeslot — Search Free Meeting Slots

Searches a recipient's calendar for available meeting slots. Busy data comes from `GetUserAvailability` (detailed FreeBusy view) and slots are computed client-side, constrained to working hours (08:00–17:00 UTC, Monday–Friday). Defaults: 30-minute slots, next 5 working days, first 3 slots.

```powershell
gomailtest ews findtimeslot --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --to targetuser@example.com

# Custom duration and count
gomailtest ews findtimeslot --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --to targetuser@example.com --duration 60 --count 5

# Explicit window
gomailtest ews findtimeslot --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --to targetuser@example.com \
    --start "2026-08-01T08:00:00Z" --end "2026-08-10T17:00:00Z"
```

### respondmeeting — Respond to Meeting Requests

Responds to a meeting request by sending an `AcceptItem`, `DeclineItem`, or
`TentativelyAcceptItem` via EWS `CreateItem`. The `--item-id` is the EWS
`ItemId` of the meeting request (obtainable from `getevents`).

> **Note:** EWS meeting responses operate on the ItemId of the calendar item
> or meeting request. On most Exchange versions, using the `CalendarItem`
> ItemId from `getevents` is sufficient; if Exchange returns
> `ErrorCalendarCannotUseIdForOccurrenceId`, try supplying the `ChangeKey`
> via `--change-key`.

By default the response is sent to the organizer (`--send-response=true`).
Set `--send-response=false` to save locally without sending.

```powershell
# Accept a meeting request
gomailtest ews respondmeeting --host mail.example.com \
    --username "CORP\serviceaccount" --password "secret" \
    --item-id "AAMkAGI2THVSAAA=" \
    --response accept

# Decline with a comment
gomailtest ews respondmeeting --host mail.example.com \
    --username "CORP\serviceaccount" --password "secret" \
    --item-id "AAMkAGI2THVSAAA=" \
    --response decline \
    --comment "Conflict with another meeting"

# Tentative, include ChangeKey for Exchange concurrency control
gomailtest ews respondmeeting --host mail.example.com \
    --username "CORP\serviceaccount" --password "secret" \
    --item-id "AAMkAGI2THVSAAA=" \
    --change-key "FwAAAA==" \
    --response tentative \
    --send-response=false
```

### freebusy — Free/Busy Availability Test

Tests EWS Free/Busy availability for one or more mailboxes via `GetUserAvailability`. Returns a deterministic **PASS/FAIL** result with per-mailbox event counts, status breakdown, and actionable diagnostics. All parameters (`--mailbox`, `--start`, `--end`) are required.

Use this action to:
- Verify a service account can query free/busy data for target mailboxes
- Confirm calendar availability is accessible before scheduling workflows
- Diagnose permission or mailbox issues (`ErrorCalendarNoFreeBusyAccess`, etc.)

```powershell
# Basic free/busy test — required: --mailbox, --start, --end
gomailtest ews freebusy --host mail.example.com \
    --username "CORP\serviceaccount" --password "secret" \
    --mailbox target@example.com \
    --start "2026-08-01T08:00:00Z" --end "2026-08-01T17:00:00Z"

# With explicit timezone for display
gomailtest ews freebusy --host mail.example.com \
    --username "CORP\serviceaccount" --password "secret" \
    --mailbox target@example.com \
    --start "2026-08-01T08:00:00Z" --end "2026-08-01T17:00:00Z" \
    --timezone "Europe/Warsaw"

# Multiple mailboxes in one request (primary --mailbox + extra --to)
gomailtest ews freebusy --host mail.example.com \
    --username "CORP\serviceaccount" --password "secret" \
    --mailbox alice@example.com \
    --to "bob@example.com,carol@example.com" \
    --start "2026-08-01T08:00:00Z" --end "2026-08-01T17:00:00Z"

# Custom slot interval (5-60 minutes, default: 30)
gomailtest ews freebusy --host mail.example.com \
    --username "CORP\serviceaccount" --password "secret" \
    --mailbox target@example.com \
    --start "2026-08-01T08:00:00Z" --end "2026-08-01T17:00:00Z" \
    --interval 15
```

**Sample PASS output:**
```
Testing EWS Free/Busy for 1 mailbox(es) via https://mail.example.com:443/EWS/Exchange.asmx
  Time window: 2026-08-01T08:00:00Z — 2026-08-01T17:00:00Z (UTC)
  Timezone:    UTC
  Interval:    30 minutes

✓ PASS  target@example.com (3 event(s), response time: 187 ms)
  Events: 3 total  Busy:2  Tentative:1
  Busy  2026-08-01 09:00 UTC — 10:00 UTC
  Busy  2026-08-01 13:00 UTC — 14:00 UTC
  Tentative  2026-08-01 15:00 UTC — 16:00 UTC
```

**Sample FAIL output (no free/busy access):**
```
✗ FAIL  target@example.com — EWS error ErrorCalendarNoFreeBusyAccess: The caller does not have access to free/busy data.
```

**Troubleshooting `freebusy` failures:**

| Error | Cause | Resolution |
|-------|-------|------------|
| `ErrorCalendarNoFreeBusyAccess` | Service account lacks permission to view mailbox free/busy | Grant `AvailabilityAddressSpace` or delegate/impersonation rights |
| `ErrorMailboxNotFound` / `ErrorNameResolutionNoResults` | Target mailbox does not exist or SMTP address is wrong | Verify `--mailbox` address; use `ews autodiscover` to confirm |
| `HTTP 401 Unauthorized` | Wrong credentials or expired token | Re-authenticate; check `--username`/`--password`/`--accesstoken` |
| `HTTP 503 / EWS throttling` | Request rate limit hit | Reduce request frequency; consider `--timeout` increase |
| `freebusy --end must be after --start` | Invalid time range | Ensure `--start` is before `--end` |
| `invalid --timezone` | Unknown IANA timezone name | Use a valid IANA name like `UTC`, `Europe/London`, `America/New_York` |

### sendmail — Send an Email

Sends an email via EWS `CreateItem`. A copy is kept in Sent Items only with
`--save-to-sent`. The sender is the authenticated user, or the mailbox given with
`--mailbox` (see [Impersonation](#impersonation)).

```powershell
gomailtest ews sendmail --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --to recipient@example.com --subject "Test" --body "plain text"

# HTML body
gomailtest ews sendmail --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --to recipient@example.com --subject "Test" --bodyhtml "<p>html</p>"

# Send from a template file (Go text/template variables via --template-vars)
gomailtest ews sendmail --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --template .\message.eml --template-vars Name=World
```

- `--template` with a `.eml` file parses the rendered message and maps its
  recognised fields (`To`/`Cc`/`Subject`/text and HTML bodies) onto
  `CreateItem`; recipient flags win over the EML headers when both are given.
  The EML `From` header is ignored (EWS sends as the authenticated or impersonated user), and
  `Bcc` recipients and headers without a `CreateItem` mapping are logged as
  skipped. Any other extension is rendered and used as the HTML body.
  Mutually exclusive with `--body`/`--bodyhtml`.
- `--template-vars key=value` (repeatable) supplies variables referenced as
  `{{.key}}` in the template.

### draft — Save an Email as a Draft (does not send)

Creates an email via EWS `CreateItem` with `MessageDisposition="SaveOnly"` and
stores it in the mailbox's **Drafts** folder without sending it. Accepts the same
flags as `sendmail` except `--save-to-sent` (a draft is never sent).

```powershell
gomailtest ews draft --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --to recipient@example.com --subject "Test" --body "plain text" \
    --messageid "test-123@example.com"
```

`--messageid` and `--messageidsuffix` set an `X-Message-ID` custom header;
they do not override the Internet Message-ID generated by Exchange. The flags
are mutually exclusive, and `--messageidsuffix` replaces the domain after `@`
in a generated header value. Both options are available on `draft` as well.

### exportmessages — Search and Export Messages as .eml

Searches all mail folders by `--messageid` and/or `--subject` (substring match) via
`FindItem`, fetches the raw MIME content of each match via `GetItem`, and
writes it as a `.eml` file to the export directory. At least one of
`--messageid` or `--subject` is required.

```powershell
# Search by Message-ID
gomailtest ews exportmessages --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --messageid "<abc123@example.com>"

# Search by subject substring
gomailtest ews exportmessages --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --subject "Invoice"

# Custom export directory and result count
gomailtest ews exportmessages --host mail.example.com \
    --username "CORP\user" --password "secret" \
    --subject "Invoice" --exportdir C:\exports --count 50
```

- Exported filenames are `{sanitized-subject}_{last-16-chars-of-item-id}.eml`.
- `--exportdir` defaults to the OS temp directory when omitted.
- Use `deletemessages` to move matching messages to Deleted Items, or pass
  `--delete` to remove each match only after its export succeeds.

```powershell
gomailtest ews deletemessages --host mail.example.com --username "CORP\user" \
    --password "secret" --subject "Invoice"
gomailtest ews exportmessages --host mail.example.com --username "CORP\user" \
    --password "secret" --subject "Invoice" --delete
```

## Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--host` | *(required)* | Exchange server hostname or IP address |
| `--port` | `443` | HTTPS port |
| `--timeout` | `30` | Connection timeout in seconds |
| `--ewspath` | `/EWS/Exchange.asmx` | EWS endpoint path. Must start with `/` and must not contain `@`, a scheme, whitespace, or `\` |
| `--autodiscoverpath` | `/autodiscover/autodiscover.svc` | Autodiscover endpoint path (same restrictions as `--ewspath`) |
| `--username` | | Username: `DOMAIN\user` for NTLM, email for Basic/Bearer |
| `--password` | | Password |
| `--accesstoken` | | OAuth2 Bearer token |
| `--authmethod` | `auto` | Auth method: `NTLM`, `Basic`, `Bearer`, `auto` |
| `--domain` | | AD domain for NTLM (optional; can be embedded in username) |
| `--mailbox` | | SMTP address of the mailbox to act as, see [Impersonation](#impersonation); **required** primary Free/Busy mailbox for `freebusy` |
| `--to` / `--cc` | | Comma-separated recipients (sendmail, sendinvite/getschedule/findtimeslot use `--to` as a single recipient; freebusy uses `--to` for optional additional mailboxes) |
| `--subject` | `Automated Tool Notification` (empty for exportmessages) | Email subject (sendmail); subject substring to search for (exportmessages) |
| `--body` | test message | Email body text (sendmail) |
| `--bodyhtml` | | HTML body content, overrides `--body` (sendmail) |
| `--body-source` | `static` | Body used when no `--body`, `--bodyhtml` or `--template` is given (by flag, env var or config file): `static` (default) sends one of 20 built-in sample texts, picked at random, with the placeholder text as the last line, adds `X-Testing`, language and encoding headers, and, unless `--subject` is given, takes the subject from the sample; `wikipedia` fetches a random featured article from en.wikipedia.org (see the README section "sendmail default body"), skipping articles already in this action's default log, and, unless `--subject` is given, sets the subject to `Wikipedia: <title>`; `rfc` does the same with a random RFC from the IETF archive at rfc-editor.org, with subject `RFC <number>: <title>`; `poetry` does the same with a random public domain poem from poetrydb.org, with subject `Poem: <title> by <author>` (sendmail) |
| `--body-categories` | | Comma-separated Wikipedia categories for `--body-source wikipedia` (`Category:` prefix optional); empty uses the built-in list of FA-Class technology and science categories (sendmail) |
| `--messageid` | | Complete value for the `X-Message-ID` custom header (sendmail/draft) |
| `--messageidsuffix` | | Domain suffix for the generated `X-Message-ID` (sendmail/draft) |
| `--template` | | Message template file with Go `text/template` variables: `.eml` fields are mapped to `CreateItem`, any other extension is used as the HTML body (sendmail) |
| `--template-vars` | | Template variable in `key=value` form, referenced as `{{.key}}` (repeatable, sendmail) |
| `--messageid` | | Internet Message-ID to search for (exportmessages) |
| `--exportdir` | OS temp dir | Directory for the export folder (exportmessages) |
| `--delete` | `false` | Delete after successful export (`exportmessages`) |
| `--count` | action-specific: `10` (listmail, getevents), `3` (findtimeslot), `25` (exportmessages) | Maximum number of results to return |
| `--timezone` | `UTC` | IANA timezone name for display/interpretation of Free/Busy times (freebusy) |
| `--interval` | `30` | Merged free/busy slot interval in minutes (5-60, freebusy) |
| `--skipverify` | `false` | Skip TLS certificate verification (self-signed certs). Not applied to Autodiscover v2 against `outlook.office365.com` |
| `--allow-insecure-auth` | `false` | Troubleshooting: send credentials over HTTP port 80 (`EWSALLOWINSECUREAUTH`) |
| `--tlsversion` | `1.2` | Minimum TLS version: `1.2`, `1.3` |
| `--proxy` | | HTTP/HTTPS or SOCKS5 proxy URL |
| `--ipv4` | `false` | Force IPv4: resolve --host to an A record and connect over IPv4 |
| `--ipv6` | `false` | Force IPv6: resolve --host to an AAAA record and connect over IPv6 |
| `--verbose` | `false` | Enable verbose output |
| `--quiet`, `-q` | `false` | Suppress all output; data actions print only data (see [quiet mode](../actions/README.md#quiet-mode)). Not with `--verbose` (env `EWSQUIET`) |
| `--oneline` | `false` | Print one line that summarises the action (see [one-line mode](../actions/README.md#one-line-mode)). Not with `--quiet` or `--verbose` (env `EWSONELINE`) |
| `--loglevel` | `INFO` | Logging level: `DEBUG`, `INFO`, `WARN`, `ERROR` |
| `--logformat` | `csv` | Log file format: `csv`, `json` |

## Environment Variables

All flags can be set via environment variables using the `EWS` prefix:

| Variable | Flag equivalent | Description |
|----------|----------------|-------------|
| `EWSHOST` | `--host` | Exchange server hostname |
| `EWSPORT` | `--port` | HTTPS port |
| `EWSTIMEOUT` | `--timeout` | Connection timeout in seconds |
| `EWSPATH` | `--ewspath` | EWS endpoint path |
| `EWSAUTODISCOVERPATH` | `--autodiscoverpath` | Autodiscover path |
| `EWSUSERNAME` | `--username` | Username |
| `EWSPASSWORD` | `--password` | Password |
| `EWSACCESSTOKEN` | `--accesstoken` | OAuth2 Bearer token |
| `EWSAUTHMETHOD` | `--authmethod` | Auth method |
| `EWSDOMAIN` | `--domain` | AD domain for NTLM |
| `EWSMAILBOX` | `--mailbox` | Impersonation mailbox (most actions); required primary Free/Busy mailbox (freebusy) |
| `EWSTO` | `--to` | Recipient(s) (sendmail: comma-separated; other actions: single recipient; freebusy: optional extra mailboxes) |
| `EWSCC` | `--cc` | Comma-separated CC recipients (sendmail) |
| `EWSSUBJECT` | `--subject` | Email subject (sendmail); subject substring to search for (exportmessages) |
| `EWSBODY` | `--body` | Email body text (sendmail) |
| `EWSBODYHTML` | `--bodyhtml` | HTML body content (sendmail) |
| `EWSBODYSOURCE` | `--body-source` | `static`, `wikipedia`, `rfc` or `poetry` (sendmail) |
| `EWSBODYCATEGORIES` | `--body-categories` | Wikipedia categories for the default body (sendmail) |
| `EWSTEMPLATE` | `--template` | Message template file (sendmail) |
| `EWSTEMPLATEVARS` | `--template-vars` | Template variables in `key=value` form (sendmail) |
| `EWSMESSAGEID` | `--messageid` | `X-Message-ID` value (sendmail/draft); Internet Message-ID search value (exportmessages) |
| `EWSDELETE` | `--delete` | Delete each matching message after successful export |
| `EWSMESSAGEIDSUFFIX` | `--messageidsuffix` | Domain suffix for generated `X-Message-ID` (sendmail/draft) |
| `EWSEXPORTDIR` | `--exportdir` | Export directory (exportmessages) |
| `EWSCOUNT` | `--count` | Maximum number of results (listmail, getevents, findtimeslot, exportmessages) |
| `EWSTIMEZONE` | `--timezone` | IANA timezone name for Free/Busy display (freebusy, default: UTC) |
| `EWSINTERVAL` | `--interval` | Merged free/busy slot interval in minutes (freebusy, default: 30) |
| `EWSSKIPVERIFY` | `--skipverify` | Skip TLS verification |
| `EWSTLSVERSION` | `--tlsversion` | Minimum TLS version |
| `EWSPROXY` | `--proxy` | Proxy URL |
| `EWSLOGFORMAT` | `--logformat` | Log format |
| `EWSITEMID` | `--item-id` | EWS ItemId for meeting response (respondmeeting) |
| `EWSCHANGEKEY` | `--change-key` | Optional EWS ChangeKey (respondmeeting) |
| `EWSRESPONSE` | `--response` | Meeting response: accept, decline, tentative (respondmeeting) |
| `EWSCOMMENT` | `--comment` | Optional comment in meeting response (respondmeeting) |
| `EWSSENDRESPONSE` | `--send-response` | Send response to organizer; default `true` (respondmeeting) |

```powershell
# Set credentials via environment variables
$env:EWSHOST     = "mail.example.com"
$env:EWSUSERNAME = "CORP\user"
$env:EWSPASSWORD = "secret"

gomailtest ews testauth
gomailtest ews getfolder
```

## Exchange Version Support

EWS is available on Exchange Server 2007 through Exchange Server 2019. Microsoft deprecated EWS for Exchange Online (Microsoft 365) on October 1, 2026 — use `gomailtest msgraph` for Exchange Online workloads.

## Authentication Methods

| Method | When to use |
|--------|-------------|
| NTLM | On-premises Exchange with Active Directory |
| Basic | Exchange with basic auth enabled (legacy) |
| Bearer | Hybrid or modern auth with OAuth2 token |

## Log Files

CSV and JSON log files are created with the pattern `_ewstool_{action}_{date}.{ext}`:

```
_ewstool_testconnect_20260427.csv
_ewstool_testauth_20260427.csv
_ewstool_getfolder_20260427.csv
_ewstool_autodiscover_20260427.csv
```

## Impersonation

With `--mailbox` every action except `testconnect`, `autodiscover` and `freebusy`
works on that mailbox instead of the account's own: `sendmail` sends as its
owner, and `deletemessages` deletes there. The request contains the EWS
`ExchangeImpersonation` header with the SMTP address.

The account needs the `ApplicationImpersonation` role. In the Exchange
Management Shell, limited to the members of a management scope:

```powershell
New-ManagementScope -Name "gomailtest" -RecipientRestrictionFilter "Name -eq 'target'"
New-ManagementRoleAssignment -Name "gomailtest" -Role ApplicationImpersonation -User "CORP\serviceaccount" -CustomRecipientWriteScope "gomailtest"
```

Without the scope, the account may act as every mailbox. If `--mailbox` is equal
to `--username`, no impersonation is requested and no role is needed.

## Troubleshooting

| Error | Cause | Resolution |
|-------|-------|------------|
| `HTTP 401 Unauthorized` on testconnect | Expected — server is alive, needs auth | Use `testauth` with credentials |
| `the account may not act as ...` | The account may not impersonate the mailbox of `--mailbox` | Assign the `ApplicationImpersonation` role, see [Impersonation](#impersonation) |
| `HTTP 403 Forbidden` | EWS blocked or insufficient permissions | Check EWS is enabled; verify CAS settings |
| `x509: certificate signed by unknown authority` | Self-signed or private CA cert | Use `--skipverify` for testing only |
| `connection refused` | Wrong host/port or firewall | Verify `--host` and `--port`; check firewall rules |
| `NTLM: authentication failed` | Wrong credentials or domain | Verify `DOMAIN\user` format or use `--domain` flag |
| `autodiscover requires --username (email address)` | Non-email username passed | Pass a valid email address to `--username` |
| `ErrorCalendarNoFreeBusyAccess` (freebusy) | Service account lacks permission to view free/busy | Grant `AvailabilityAddressSpace` or delegate/impersonation rights |
| `ErrorMailboxNotFound` (freebusy) | Target mailbox does not exist or address is wrong | Verify `--mailbox` address; use `autodiscover` to confirm |
| `freebusy --end must be after --start` | Invalid time range supplied | Ensure `--start` is earlier than `--end` |
| `invalid --timezone` (freebusy) | Unknown IANA timezone name | Use a valid name: `UTC`, `Europe/London`, `America/New_York` |

## Related Documentation

- [README.md](../../README.md) — Project overview
- [docs/protocols/msgraph.md](msgraph.md) — Microsoft Graph (Exchange Online)
- [INTEGRATION_TESTS.md](../INTEGRATION_TESTS.md) — Integration test guide
- [UNIT_TESTS.md](../UNIT_TESTS.md) — Unit test documentation

                          ..ooOO END OOoo..
