# draft

Builds a message like [sendmail](sendmail.md) but saves it in the mailbox's Drafts folder without sending it. Offered by EWS, msgraph and Gmail.

## Commands

```bash
gomailtest ews draft --host mail.example.com --username 'CONTOSO\user' --password "..." \
  --to rcpt@example.com --subject "Draft test"

gomailtest msgraph draft --tenantid "..." --clientid "..." --secret "..." \
  --mailbox user@example.com --to rcpt@example.com

gomailtest gmail draft --credentials sa.json --mailbox user@example.com --to rcpt@example.com
```

With msgraph and Gmail, a draft without recipients is addressed to `--mailbox`.

## Key flags

Variables are the protocol prefix plus the flag name without hyphens (`EWSTO`, `GMAILBODYHTML`).

| Flag | EWS | msgraph | Gmail |
|------|:---:|:-------:|:-----:|
| `--to`, `--cc`, `--subject`, `--body`, `--bodyhtml` | ✓ | ✓ | ✓ |
| `--template`, `--template-vars`, `--attachments`, `--inline-attachments` | ✓ | ✓ | ✓ |
| `--bcc`, `--header`, `--priority` | — | ✓ | ✓ |
| `--messageid`, `--messageidsuffix` (`X-Message-ID` header) | ✓ | ✓ | — |

`draft` has no `--body-source`, `--save-to-sent` or `--mimebase64`.

## Permissions

- **msgraph** needs `Mail.ReadWrite`; `Mail.Send` is not enough.
- **Gmail** needs the `gmail.compose` scope; `gmail.send` is not enough.

## Log files

`_<prefix>_draft_<date>.csv`, prefix `ewstool`, `msgraphtool` or `gmailtool` ([location](README.md#log-files)). EWS columns: `Action, Status, Server, Port, Username, To, Subject, Response_Time_ms, Error`. msgraph and Gmail rows have [no header](README.md#log-files) and follow their `sendmail` layout.

## See also

[sendmail](sendmail.md) · Protocol docs: [EWS](../protocols/ews.md#draft--save-an-email-as-a-draft-does-not-send), [msgraph](../protocols/msgraph.md#draft--save-an-email-as-a-draft-does-not-send), [Gmail](../protocols/gmail.md#draft--save-an-email-as-a-draft-does-not-send)
