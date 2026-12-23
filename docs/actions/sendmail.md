# sendmail

Sends a message and reports whether the server accepted it. IMAP and POP3 are access protocols and have no `sendmail`.

| Protocol | How the message is submitted | Required |
|----------|------------------------------|----------|
| SMTP | `MAIL FROM` / `RCPT TO` / `DATA` | `--host`, `--from`, `--to` |
| JMAP | `Email` creation plus `EmailSubmission` | `--host`, credentials, `--to` |
| EWS | `CreateItem` | `--host`, credentials, `--to` |
| msgraph | `POST /users/{mailbox}/sendMail` | app credentials, `--mailbox` |
| Gmail | `users.messages.send` | authentication, `--mailbox` |

With msgraph and Gmail, a message without `--to`, `--cc` and `--bcc` goes to `--mailbox` itself. An `.eml` `--template` can supply the recipients instead of `--to`.

## Commands

```bash
gomailtest smtp sendmail --host smtp.example.com --port 587 \
  --from sender@example.com --to rcpt@example.com --username sender@example.com --password "..."

gomailtest jmap sendmail --host jmap.example.com --accesstoken "..." \
  --username sender@example.com --to rcpt@example.com --save-to-sent

gomailtest ews sendmail --host mail.example.com --username 'CONTOSO\user' --password "..." \
  --to rcpt@example.com --subject "EWS test"

gomailtest msgraph sendmail --tenantid "..." --clientid "..." --secret "..." \
  --mailbox sender@example.com --to rcpt@example.com --bodyhtml "<p>Hello</p>"

gomailtest gmail sendmail --credentials sa.json --mailbox sender@example.com --to rcpt@example.com
```

## Key flags

Variables are the protocol prefix plus the flag name without hyphens (`SMTPTO`, `EWSSAVETOSENT`, `MSGRAPHINLINEATTACHMENTS`).

| Flag | SMTP | JMAP | EWS | msgraph | Gmail |
|------|:----:|:----:|:---:|:-------:|:-----:|
| `--to`, `--cc` | ✓ | ✓ | ✓ | ✓ | ✓ |
| `--bcc` | ✓ | ✓ | — | ✓ | ✓ |
| `--from` | ✓ | — | — | — | — |
| `--subject`, `--body`, `--bodyhtml` | ✓ | ✓ | ✓ | ✓ | ✓ |
| `--body-source`, `--body-categories` | ✓ | ✓ | ✓ | ✓ | ✓ |
| `--template`, `--template-vars` | ✓ | ✓ | ✓ | ✓ | ✓ |
| `--attachments`, `--inline-attachments` | ✓ | ✓ | ✓ | ✓ | ✓ |
| `--header` | ✓ | — | — | ✓ | ✓ |
| `--priority` | ✓ | — | — | ✓ | ✓ |
| `--messageid`, `--messageidsuffix` | ✓ | ✓ | ✓ | ✓ | — |
| `--save-to-sent` | — | ✓ | ✓ | ✓ | no effect |
| `--mimebase64` | — | — | — | ✓ | — |
| `--queue`, `--queue-db`, `--queue-max-age` | ✓ | ✓ | ✓ | ✓ | ✓ |

- `--body-source` is `static` (default), `wikipedia`, `rfc` or `poetry`; see [sendmail default body](../../README.md#sendmail-default-body). It applies only when no `--body`, `--bodyhtml` or `--template` is given.
- `--template` with a `.eml` file: SMTP and Gmail send it as the complete message; JMAP, EWS and msgraph copy its recognised fields into their own message. Any other extension is used as the HTML body.
- `--queue=auto` (default): if the server cannot accept the message because of a temporary problem, it is stored on disk, unencrypted, and the command exits with code **75**: *not delivered yet*. `gomailtest queue run` or a running `serve` delivers it. `--queue=always` stores every message, `--queue=off` none. See [Message queue](../queue.md).

## Protocol differences

- **Subject and body defaults** (with `--body-source static`, a random sample is put above the body, sets the subject and adds headers). SMTP: `SMTP Test` and `This is a test message from smtptool`. The others: `Automated Tool Notification` and `It's a test message, please ignore`.
- **HTML.** SMTP and Gmail send `--body` and `--bodyhtml` as alternative parts, and so does JMAP. With EWS and msgraph, `--bodyhtml` replaces the text body.
- **Message-ID.** SMTP and JMAP set the real `Message-ID`. EWS and msgraph set an `X-Message-ID` header only, because the server assigns the Message-ID.
- **SMTP** logs in only if credentials are given, upgrades with STARTTLS automatically, sends `--bcc` in the envelope only, and can deliver straight to the recipient domain's MX with `--use-mx` (used instead of `--host`, on port 25 if you pass `--port 25`).
- **JMAP** takes the sender from the template's `From`, then `--username`. The account needs a sending identity for it.
- **msgraph** `--mimebase64 message.eml` sends the file unchanged and cannot be combined with content, recipient or `--save-to-sent` flags.
- **Gmail** always keeps a copy in Sent Mail.

## Log files

`_<prefix>_sendmail_<date>.csv` ([prefixes and location](README.md#log-files)), for example `_smtptool_sendmail_2026-01-09.csv`.

| Protocol | Columns |
|----------|---------|
| SMTP | `Action, Status, Server, Port, Connect_Address, From, To, Cc, Bcc, Subject, Body_Type, Attachment_Count, SMTP_Response_Code, Message_ID, TLS_Version, Cipher_Suite, Cipher_Strength, Cert_Subject, Cert_Issuer, Cert_SANs, Cert_Valid_From, Cert_Valid_To, Cert_Verification_Status, Error` |
| JMAP | `Action, Status, Server, To, Subject, Error` |
| EWS | `Action, Status, Server, Port, Username, To, Subject, Response_Time_ms, Error` |
| msgraph | `Action, Status, Mailbox, To, Cc, Bcc, Subject, Body_Type, Attachment_Count` |
| Gmail | `Action, Status, Mailbox, To, Subject` |

For a message put in the [queue](../queue.md) the status is `QUEUED`.

`--body-source` reads these logs to avoid repeating an article, RFC or poem already named in a subject.

## See also

[draft](draft.md) · Protocol docs: [SMTP](../protocols/smtp.md#sendmail--end-to-end-email-sending), [JMAP](../protocols/jmap.md#sendmail--send-an-email), [EWS](../protocols/ews.md#sendmail--send-an-email), [msgraph](../protocols/msgraph.md#sendmail--send-email-messages), [Gmail](../protocols/gmail.md#sendmail--send-an-email) · [HTTP serve mode](../protocols/serve.md)
