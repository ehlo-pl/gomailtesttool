# listfolders

Lists the mailbox's folders (labels on Gmail) with message counts. POP3 has no folders.

## Commands

```bash
gomailtest imap listfolders --host imap.example.com --imaps --username user@example.com --password "..."
gomailtest jmap listfolders --host jmap.example.com --accesstoken "..."
gomailtest ews listfolders --host mail.example.com --username 'CONTOSO\user' --password "..."
gomailtest msgraph listfolders --tenantid "..." --clientid "..." --secret "..." --mailbox user@example.com
gomailtest gmail listfolders --credentials sa.json --mailbox user@example.com
```

`jmap getmailboxes` is an alias of `jmap listfolders`.

## Key flags

The action has no flags of its own; only the [connection and credential flags](README.md#connection-and-credential-flags). For another mailbox use `--mailbox` (`EWSMAILBOX` impersonation, `MSGRAPHMAILBOX`, `GMAILMAILBOX`).

## Protocol differences

| Protocol | Shown | Scope |
|----------|-------|-------|
| IMAP | name, attributes, messages, unseen | all folders returned by `LIST` |
| JMAP | name, role, total, unread | all mailboxes |
| EWS | name, total, unread | direct children of the mailbox root |
| msgraph | name, total, unread, child folder count | top-level folders |
| Gmail | name, type, total, unread | all labels |

`--output json` changes the output for msgraph and Gmail only ([details](README.md#output-format)).
- `--quiet` prints one tab-separated line per folder: name, total, unread ([details](README.md#quiet-mode)).

## Log files

`_<prefix>_listfolders_<date>.csv` ([prefixes and location](README.md#log-files)), one row per folder.

| Protocol | Columns |
|----------|---------|
| IMAP | `Action, Status, Server, Port, Folder_Name, Attributes, Total_Messages, Unseen, Error` |
| JMAP | `Action, Status, Server, Mailbox_Id, Mailbox_Name, Role, Total_Emails, Unread_Emails, Parent_Id, Error` |
| EWS | `Action, Status, Server, Port, Username, Folder_Name, Total_Count, Unread_Count, Folder_ID, Response_Time_ms, Error` |
| msgraph | `Action, Status, Mailbox, Name, Total_Items, Unread_Items, Child_Folders, Error` (`Error` is empty) |
| Gmail | `Action, Status, Mailbox, Label_ID, Name, Type, Total_Messages, Unread_Messages` |

## See also

[listmail](listmail.md) · Protocol docs: [IMAP](../protocols/imap.md#listfolders--list-mailbox-folders), [JMAP](../protocols/jmap.md#listfolders--list-mailboxes-folders), [EWS](../protocols/ews.md#listfolders--list-mail-folders), [msgraph](../protocols/msgraph.md), [Gmail](../protocols/gmail.md)
