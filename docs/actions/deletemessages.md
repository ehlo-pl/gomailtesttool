# deletemessages

Deletes messages that match a Message-ID and/or subject. The exit code is `1` if any of them could not be deleted. Only msgraph asks before deleting; **all the others delete as soon as they are run**. A subject is a substring match, so check what it matches first, for example with [exportmessages](exportmessages.md) and the same criteria.

## Commands

```bash
gomailtest imap deletemessages --host imap.example.com --imaps --username user@example.com --password "..." \
  --messageid "<id@example.com>"
gomailtest pop3 deletemessages --host pop.example.com --pop3s --username user@example.com --password "..." \
  --messageid "<id@example.com>"
gomailtest jmap deletemessages --host jmap.example.com --accesstoken "..." --messageid "<id@example.com>"
gomailtest ews deletemessages --host mail.example.com --username 'CONTOSO\user' --password "..." \
  --messageid "<id@example.com>"
gomailtest msgraph removemessages --tenantid "..." --clientid "..." --secret "..." \
  --mailbox user@example.com --messageid "<id@example.com>"
gomailtest gmail deletemessages --credentials sa.json --mailbox user@example.com \
  --messageid "<id@example.com>"
```

`msgraph deletemessages` is an alias of `msgraph removemessages`.

## Key flags

| Flag | Env suffix | Protocols | Meaning |
|------|-----------|-----------|---------|
| `--messageid` | `MESSAGEID` | all | Internet Message-ID |
| `--subject` | `SUBJECT` | all | Subject substring |
| `--count` (default 25) | `COUNT` | all | Maximum messages to delete |
| `--mailbox` | `IMAPMAILBOX` | IMAP | Folder to search (default `INBOX`) |
| `--folder` | `MSGRAPHFOLDER` | msgraph | Search one folder; alone, select its newest messages |
| `--confirmdelete` | `MSGRAPHCONFIRMDELETE` | msgraph | Ask once for the whole set instead of per message |
| `--permanent` | `MSGRAPHPERMANENT` | msgraph | Delete permanently |
| `--search` | `GMAILSEARCH` | Gmail | Raw Gmail query; overrides `--messageid` and `--subject` |

At least one of `--messageid` or `--subject` is required; msgraph also accepts `--folder` alone and Gmail `--search` alone.

## What happens to a deleted message

| Protocol | Result |
|----------|--------|
| IMAP | Flagged `\Deleted` and expunged: permanent. Without `UIDPLUS`, refused if other messages are already flagged `\Deleted`. |
| POP3 | `DELE`, committed at `QUIT`: permanent |
| JMAP | `Email/set` destroy: permanent |
| EWS | Moved to Deleted Items |
| msgraph | Moved to Deleted Items; permanent with `--permanent` |
| Gmail | Moved to Trash |

The same applies to `exportmessages --delete`.

## msgraph confirmation

`removemessages` lists the matches and asks `[y/N]` for each one. There is no flag that skips the question, so for unattended use feed the answer on standard input, for example `echo y | gomailtest msgraph removemessages ... --confirmdelete`. With `--output json` the preview goes to stderr and the results to stdout.

## Log files

`_<prefix>_deletemessages_<date>.csv` ([prefixes and location](README.md#log-files)); msgraph writes `_msgraphtool_removemessages_<date>.csv`. IMAP, POP3, JMAP and EWS use the same columns as [exportmessages](exportmessages.md#output-and-log-files), with an empty file column. msgraph columns: `Action, Status, Mailbox, Result, Message_ID, File_Path` (the file column is empty). Gmail columns: `Action, Status, Mailbox, Result, Gmail_ID`.

## See also

[exportmessages](exportmessages.md) · Protocol docs: [IMAP](../protocols/imap.md), [POP3](../protocols/pop3.md), [JMAP](../protocols/jmap.md), [EWS](../protocols/ews.md), [msgraph](../protocols/msgraph.md#removemessages--remove-matching-messages), [Gmail](../protocols/gmail.md#deletemessages--search-and-move-messages-to-trash)
