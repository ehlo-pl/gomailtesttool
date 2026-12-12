# listmail

Lists messages with their subject, sender and date. It does not download or change them.

## Commands

```bash
gomailtest imap listmail --host imap.example.com --imaps --username user@example.com --password "..." \
  --mailbox INBOX --count 20
gomailtest pop3 listmail --host pop.example.com --pop3s --username user@example.com --password "..." \
  --maxmessages 20
gomailtest jmap listmail --host jmap.example.com --accesstoken "..." --count 20
gomailtest ews listmail --host mail.example.com --username 'CONTOSO\user' --password "..." --count 20
gomailtest msgraph listmail --tenantid "..." --clientid "..." --secret "..." \
  --mailbox user@example.com --folder sentitems --count 20
gomailtest gmail listmail --credentials sa.json --mailbox user@example.com --label SENT --count 20
```

## Key flags

| Protocol | How many | Env | Default | Which folder |
|----------|----------|-----|---------|--------------|
| IMAP | `--count` | `IMAPCOUNT` | 10 | `--mailbox` (`IMAPMAILBOX`, default `INBOX`) |
| POP3 | `--maxmessages` | `POP3MAXMESSAGES` | 100 | the single POP3 maildrop |
| JMAP | `--count` | `JMAPCOUNT` | 3 | inbox only |
| EWS | `--count` | `EWSCOUNT` | 10 | inbox only |
| msgraph | `--count` | `MSGRAPHCOUNT` | 3 | `--folder` (`MSGRAPHFOLDER`, default `inbox`) |
| Gmail | `--count` | `GMAILCOUNT` | 3 | `--label` (`GMAILLABEL`, default `INBOX`) |

Note that `--mailbox` names a folder for IMAP, but the mailbox owner's address for EWS, msgraph and Gmail.

`msgraph getinbox` and `gmail getinbox` are deprecated forms of `listmail`.

## Protocol differences

- **POP3** also reports the total message count and size, and the UIDL of each message if the server supports it.
- **IMAP** shows the UID of each message.
- **JMAP** shows a short preview of each message.
- `--output json` changes the output for msgraph and Gmail only ([details](README.md#output-format)).
- `--quiet` prints one tab-separated line per message: ID, date, from, subject, Message-ID ([details](README.md#quiet-mode)).

## Log files

`_<prefix>_listmail_<date>.csv` ([prefixes and location](README.md#log-files)), one row per message.

| Protocol | Columns |
|----------|---------|
| IMAP | `Action, Status, Server, Port, Mailbox, UID, Subject, From, To, Date, MessageID, Error` |
| POP3 | `Action, Status, Server, Port, Total_Messages, Total_Size, Message_Number, Subject, From, To, Date, MessageID, UIDL, Error` |
| JMAP | `Action, Status, Server, Subject, From, To, ReceivedAt, MessageID, Preview, Error` |
| EWS | `Action, Status, Server, Port, Username, Subject, From, DateTimeReceived, Response_Time_ms, Error` |
| msgraph | `Action, Status, Mailbox, Folder, Subject, From, To, Received, Message_ID` |
| Gmail | `Action, Status, Mailbox, Label, Subject, From, To, Date, Message_ID, Gmail_ID` |

## See also

[listfolders](listfolders.md) · [exportmessages](exportmessages.md) · Protocol docs: [IMAP](../protocols/imap.md#listmail--list-newest-messages), [POP3](../protocols/pop3.md#listmail--list-messages), [JMAP](../protocols/jmap.md#listmail--list-recent-inbox-messages), [EWS](../protocols/ews.md#listmail--list-recent-inbox-messages), [msgraph](../protocols/msgraph.md), [Gmail](../protocols/gmail.md#listmail--list-recent-messages-by-label)
