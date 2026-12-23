# exportmessages

Finds messages by Message-ID and/or subject and saves each as a `.eml` file. An existing file with other content is never overwritten: the new one gets `_2`, `_3` and so on added to its name. The exit code is `1` if any matching message could not be exported (or, with `--delete`, deleted).

## Commands

```bash
gomailtest imap exportmessages --host imap.example.com --imaps --username user@example.com --password "..." \
  --subject "Test"
gomailtest pop3 exportmessages --host pop.example.com --pop3s --username user@example.com --password "..." \
  --messageid "<id@example.com>"
gomailtest jmap exportmessages --host jmap.example.com --accesstoken "..." --subject "Test"
gomailtest ews exportmessages --host mail.example.com --username 'CONTOSO\user' --password "..." \
  --subject "Test"
gomailtest msgraph exportmessages --tenantid "..." --clientid "..." --secret "..." \
  --mailbox user@example.com --folder inbox --count 10
gomailtest gmail exportmessages --credentials sa.json --mailbox user@example.com \
  --search "from:sender@example.com newer_than:7d"
```

## Key flags

| Flag | Env suffix | Protocols | Meaning |
|------|-----------|-----------|---------|
| `--messageid` | `MESSAGEID` | all | Internet Message-ID |
| `--subject` | `SUBJECT` | all | Subject substring |
| `--count` (default 25) | `COUNT` | all | Maximum matches to export |
| `--exportdir` | `EXPORTDIR` | all | Base directory (default: OS temp) |
| `--delete` | `DELETE` | IMAP, POP3, JMAP, EWS, msgraph | Delete each message after it is exported |
| `--mailbox` | `IMAPMAILBOX` | IMAP | Folder to search (default `INBOX`) |
| `--folder` | `MSGRAPHFOLDER` | msgraph | Search one folder; alone, export its newest messages |
| `--permanent` | `MSGRAPHPERMANENT` | msgraph | With `--delete`, delete permanently |
| `--exportmethod` | `MSGRAPHEXPORTMETHOD` | msgraph | `content` (`.eml`, default) or `exportitems` (beta API, opaque `.bin` files) |
| `--search` | `GMAILSEARCH` | Gmail | Raw Gmail query; overrides `--messageid` and `--subject` |

At least one of `--messageid` or `--subject` is required; msgraph also accepts `--folder` alone and Gmail `--search` alone. If you give both Message-ID and subject, a message must match both.

`--delete` removes mail without asking. What "delete" means differs per protocol; see [deletemessages](deletemessages.md#what-happens-to-a-deleted-message).

## Protocol differences

- **Where it searches:** IMAP one folder; POP3 the maildrop; JMAP and Gmail the whole account; EWS the `allitems` search folder; msgraph all messages unless `--folder` is set.
- **POP3** has no server-side search: the tool reads each message's headers with `TOP` until it has `--count` matches.
- `gmail searchandexport` is an alias. `msgraph searchandexport` and `msgraph exportinbox` are deprecated and write JSON, not `.eml`.
- `--quiet` prints only the path of each exported file, one per line ([details](README.md#quiet-mode)).

## Output and log files

Messages are written to `<exportdir>/export/<YYYY-MM-DD>/`, by default under the OS temp directory.

Result log: `_<prefix>_exportmessages_<date>.csv` ([prefixes and location](README.md#log-files)).

| Protocol | Columns |
|----------|---------|
| IMAP | `Action, Status, Server, Port, Mailbox, Subject, UID, Filename, Error` (`Subject` is the search value) |
| POP3 | `Action, Status, Server, Port, Message_Number, Subject, Filename, Error` |
| JMAP | `Action, Status, Server, MessageId, Subject, FilePath, Error` |
| EWS | `Action, Status, Server, Port, Username, MessageId, Subject, FilePath, Error` |
| msgraph | `Action, Status, Mailbox, Result, Message_ID, File_Path` |
| Gmail | `Action, Status, Mailbox, Result, Gmail_ID, File_Path` |

## See also

[deletemessages](deletemessages.md) · [listmail](listmail.md) · Protocol docs: [IMAP](../protocols/imap.md#exportmessages--export-matching-messages-as-eml), [POP3](../protocols/pop3.md#exportmessages--export-matching-messages-as-eml), [JMAP](../protocols/jmap.md#exportmessages--search-and-export-messages-as-eml), [EWS](../protocols/ews.md#exportmessages--search-and-export-messages-as-eml), [msgraph](../protocols/msgraph.md#exportmessages--export-matching-messages-as-eml), [Gmail](../protocols/gmail.md#exportmessages--search-and-export-as-eml)
