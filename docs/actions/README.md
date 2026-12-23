# Common actions

Reference pages for the actions that more than one protocol offers. Each page shows the command, key flags, environment variables, log files and differences per protocol. The full flag list for a protocol is in [docs/protocols/](../protocols/) and in `gomailtest <protocol> <action> --help`.

```bash
gomailtest <protocol> <action> [flags]
```

| Action | SMTP | IMAP | POP3 | JMAP | EWS | msgraph | Gmail |
|--------|:----:|:----:|:----:|:----:|:---:|:-------:|:-----:|
| [testconnect](testconnect.md) | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| [testauth](testauth.md) | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| [teststarttls](teststarttls.md) | ✓ | ✓ | ✓ | — | — | — | — |
| [sendmail](sendmail.md) | ✓ | — | — | ✓ | ✓ | ✓ | ✓ |
| [draft](draft.md) | — | — | — | — | ✓ | ✓ | ✓ |
| [listfolders](listfolders.md) | — | ✓ | — | ✓ | ✓ | ✓ | ✓ |
| [listmail](listmail.md) | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| [exportmessages](exportmessages.md) | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| [deletemessages](deletemessages.md) | — | ✓ | ✓ | ✓ | ✓ | ✓¹ | ✓ |
| [getevents](getevents.md) | — | — | — | — | ✓ | ✓ | ✓ |
| [sendinvite](sendinvite.md) | — | — | — | — | ✓ | ✓ | ✓ |
| [respondmeeting](respondmeeting.md) | — | — | — | — | ✓ | ✓ | — |
| [getschedule](getschedule.md) | — | — | — | — | ✓ | ✓ | ✓ |
| [findtimeslot](findtimeslot.md) | — | — | — | — | ✓ | ✓ | ✓ |
| [exportbearertoken](exportbearertoken.md) | — | — | — | — | — | ✓ | ✓ |

¹ On msgraph the command is `removemessages`; `deletemessages` is an alias.

Actions that only EWS has (`freebusy`, `getfolder`, `autodiscover`) are described in [docs/protocols/ews.md](../protocols/ews.md). Deprecated aliases are listed in the [main README](../../README.md#aliases-and-deprecations).

## What all actions share

### Flags and environment variables

Every environment variable is the protocol prefix plus the flag name without hyphens, for example `SMTPHOST`, `IMAPSKIPVERIFY`, `MSGRAPHSAVETOSENT`. Each command's `--help` shows the variable names. Command-line flags and environment variables take precedence over a `--config` YAML file ([config-file.md](../config-file.md)).

### Connection and credential flags

The examples in these pages assume the connection and credentials are set in the environment:

```bash
# SMTP, IMAP, POP3, JMAP (replace the prefix)
export IMAPHOST=imap.example.com IMAPUSERNAME=user@example.com IMAPPASSWORD=...
# EWS
export EWSHOST=mail.example.com EWSUSERNAME='CONTOSO\user' EWSPASSWORD=...
# Microsoft Graph
export MSGRAPHTENANTID=... MSGRAPHCLIENTID=... MSGRAPHSECRET=... MSGRAPHMAILBOX=user@example.com
# Gmail (service account with domain-wide delegation)
export GMAILCREDENTIALS=/path/sa.json GMAILMAILBOX=user@example.com
```

In PowerShell use `$env:IMAPHOST = "imap.example.com"`.

### Log files

Actions write a result log in the OS temp directory (`%TEMP%` or `$TMPDIR`):

```
_<prefix>_<action>_<YYYY-MM-DD>.csv      (--logformat csv, default)
_<prefix>_<action>_<YYYY-MM-DD>.jsonl    (--logformat json)
```

| Protocol | Prefix |
|----------|--------|
| SMTP | `smtptool` |
| IMAP | `imaptool` |
| POP3 | `pop3tool` |
| JMAP | `jmaptool` |
| EWS | `ewstool` |
| msgraph | `msgraphtool` |
| Gmail | `gmailtool` |

The path is printed when the command starts (`Logging to: ...`). Files are appended to and created with owner-only permissions. Each CSV row starts with a timestamp; the column lists in these pages leave it out.

The column names are the CSV header row and the JSON keys (plus `timestamp`). The header is written only when the CSV file is new, so a file started by an older version without one stays without one. msgraph and Gmail actions that fail before they have a result log one row with the status `Error: <message>`; `msgraph exportbearertoken` writes no log.

### Output format

`--output text|json` (`<PREFIX>OUTPUT`) exists on SMTP, IMAP, POP3, msgraph and Gmail. Only msgraph and Gmail actions change their console output with it; the SMTP, IMAP and POP3 commands accept the flag but print text either way. JMAP and EWS have no `--output` flag.

### Quiet mode

`--quiet` / `-q` (`<PREFIX>QUIET`, e.g. `SMTPQUIET`) is on every protocol and every action. It is meant for scripts and monitoring checks:

- **Operation actions** (`testconnect`, `testauth`, `teststarttls`, `sendmail`, `draft`, `sendinvite`, `respondmeeting`, `deletemessages`/`removemessages`) print nothing to stdout or stderr. Only the exit code tells the result: `0` for success, `1` for failure. `sendmail` prints the queue ID and exits with `75` if the message was [queued](../queue.md) because the server could not accept it yet.
- **Data actions** print only their data to stdout: one record per line, fields separated by a tab, with no header, progress lines or summary. Tabs and line breaks inside a field become spaces. With `--output json` (msgraph, Gmail), they print only the JSON payload.

| Action | Fields per line |
|--------|-----------------|
| `listmail`, `getinbox` | ID (IMAP UID, POP3 UIDL, JMAP/EWS/msgraph/Gmail ID), date, from, subject, Message-ID (no Message-ID on EWS) |
| `listfolders` | name, total messages, unread messages |
| `getevents` | start, end, subject, event ID |
| `getschedule` | msgraph `--view list/busy/free`: start, end, status; merged view (msgraph default, EWS): availability string, first slot. Gmail: start, end, `Busy` |
| `findtimeslot` | slot start, slot end (RFC 3339) |
| `exportmessages`, `exportinbox`, `searchandexport` | path of each exported file |
| `exportbearertoken` | the token |
| EWS `freebusy` | mailbox, start, end, status |
| EWS `getfolder` | folder ID, name, total, unread |
| EWS `autodiscover` | EWS URL (internal, then external if different) |

The result log files are still written. Runtime errors are not printed: check the exit code and the log file.

`--quiet` cannot be combined with `--verbose` or `--loglevel debug`. msgraph `removemessages --quiet` also needs `--confirmdelete`, because the confirmation prompt can't be shown. These errors are reported normally, before quiet mode starts.

```bash
gomailtest smtp testconnect --host smtp.example.com --port 587 -q && echo up || echo down
gomailtest imap listmail -q --count 50 | cut -f4      # subjects only
```

### One-line mode

`--oneline` (`<PREFIX>ONELINE`, e.g. `SMTPONELINE`) is on every protocol and every action. It prints exactly one line to stdout, built from the action's result log:

```
<date> <time> <protocol> <action> SUCCESS|FAILURE [records=N] [failed=N] [column=value ...] [error=...]
```

- The names are the result log columns in lower case. Empty columns are left out, and values longer than 100 characters are cut.
- `records` appears when the action logged more than one row, for example one per message. Only columns that are the same in all rows are then shown.
- `failed` counts rows that report a failure although the action itself succeeded.
- Values with spaces or special characters are in double quotes.
- Lists, JSON output (`--output json`) and bearer tokens are not printed. Use `--quiet` for the data itself.
- The exit code is `0` for `SUCCESS`, `1` for `FAILURE` and `75` for `QUEUED` (`sendmail` only: not delivered yet). The result log file is still written.

`--oneline` cannot be combined with `--quiet`, `--verbose` or `--loglevel debug`. msgraph `removemessages --oneline` also needs `--confirmdelete`. Missing or invalid input is reported on one line too.

```bash
gomailtest smtp testconnect --host smtp.example.com --port 587 --oneline >> checks.log
```
