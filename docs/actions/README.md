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
