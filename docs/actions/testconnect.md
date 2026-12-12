# testconnect

Checks that the server or service endpoint can be reached, and shows what it reports about itself. It does not log in.

| Protocol | What is checked | TLS |
|----------|-----------------|-----|
| SMTP | TCP connection, banner, `EHLO` capabilities, Exchange detection | only with `--smtps` |
| IMAP | TCP connection, `CAPABILITY` | with `--imaps` or `--starttls` |
| POP3 | TCP connection, greeting, `CAPA` | with `--pop3s` or `--starttls` |
| JMAP | Session discovery at `https://<host>/.well-known/jmap` | always HTTPS |
| EWS | HTTPS request to the EWS path; `401` proves the server is alive | always HTTPS |
| msgraph | HTTPS probe of `https://graph.microsoft.com` | always HTTPS |
| Gmail | HTTPS probe of `https://gmail.googleapis.com` | always HTTPS |

## Commands

```bash
gomailtest smtp testconnect --host smtp.example.com --port 25
gomailtest imap testconnect --host imap.example.com --imaps
gomailtest pop3 testconnect --host pop.example.com --pop3s
gomailtest jmap testconnect --host jmap.example.com
gomailtest ews testconnect --host mail.example.com
gomailtest msgraph testconnect
gomailtest gmail testconnect
```

## Key flags

| Flag | Env (prefix per protocol) | Protocols | Meaning |
|------|---------------------------|-----------|---------|
| `--host` | `SMTPHOST`, `IMAPHOST`, `POP3HOST`, `JMAPHOST`, `EWSHOST` | all but msgraph, Gmail | Server name (required) |
| `--port` | `…PORT` | SMTP (587), IMAP (143), POP3 (110), JMAP (443), EWS (443) | Port |
| `--smtps` / `--imaps` / `--pop3s` | `SMTPSMTPS`, `IMAPIMAPS`, `POP3POP3S` | SMTP, IMAP, POP3 | Implicit TLS; switches the default port to 465 / 993 / 995 |
| `--starttls` | `…STARTTLS` | IMAP, POP3 | Upgrade the connection before reporting |
| `--address` | `…ADDRESS` | SMTP, IMAP, POP3, JMAP | Connect to this IP or name, keep `--host` for SNI and certificate checks |
| `--use-mx` | `SMTPUSEMX` | SMTP | Treat `--host` as a domain and connect to its MX |
| `--ewspath` | `EWSPATH` | EWS | Endpoint path (default `/EWS/Exchange.asmx`) |
| `--skipverify` | `…SKIPVERIFY` | SMTP, IMAP, POP3, JMAP, EWS | Do not verify the certificate |
| `--tlsversion` | `…TLSVERSION` | SMTP, IMAP, POP3, EWS | TLS 1.2 or 1.3 |
| `--proxy` | `…PROXY` | all but JMAP | Proxy URL |
| `--ipv4` / `--ipv6` | `…IPV4` / `…IPV6` | SMTP, IMAP, POP3, JMAP, EWS | Force the IP version |
| `--logformat` | `…LOGFORMAT` | all | `csv` or `json` |

`msgraph testconnect` and `gmail testconnect` need no tenant, client, mailbox or credentials. They show whether a proxy or firewall blocks the service; an unexpected certificate issuer points to TLS inspection. They cannot test permissions; use [testauth](testauth.md) for that.

## Log files

`_<prefix>_testconnect_<date>.csv` ([prefixes and location](README.md#log-files)).

| Protocol | Columns |
|----------|---------|
| SMTP | `Action, Status, Server, Port, Connect_Address, Connected, Banner, Capabilities, Exchange_Detected, TLS_Version, Cipher_Suite, Cipher_Strength, Cert_Subject, Cert_Issuer, Cert_SANs, Cert_Valid_From, Cert_Valid_To, Cert_Verification_Status, Error` |
| IMAP | `Action, Status, Server, Port, Connected, Capabilities, TLS_Version, Error` |
| POP3 | `Action, Status, Server, Port, Connected, Greeting, Capabilities, TLS_Version, Error` |
| JMAP | `Action, Status, Server, Port, Discovery_URL, API_URL, Capabilities, Accounts, Error` |
| EWS | `Action, Status, Server, Port, EWSPath, HTTP_Status, HTTP_StatusCode, TLS_Version, Cipher_Suite, Cert_Subject, Cert_Issuer, Cert_SANs, Cert_Valid_From, Cert_Valid_To, Response_Time_ms, Error` |
| msgraph, Gmail | `Action, Status, Endpoint, HTTP_Status, HTTP_StatusCode, TLS_Version, Cipher_Suite, Cert_Subject, Cert_Issuer, Cert_SANs, Cert_Valid_From, Cert_Valid_To, Response_Time_ms, Error` |

## See also

[testauth](testauth.md) · [teststarttls](teststarttls.md) · Protocol docs: [SMTP](../protocols/smtp.md), [IMAP](../protocols/imap.md), [POP3](../protocols/pop3.md), [JMAP](../protocols/jmap.md), [EWS](../protocols/ews.md), [msgraph](../protocols/msgraph.md), [Gmail](../protocols/gmail.md)
