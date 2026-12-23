# testauth

Logs in (or acquires a token) and reports whether the credentials are accepted. Nothing is sent or changed.

| Protocol | Methods | What proves success |
|----------|---------|---------------------|
| SMTP | PLAIN, LOGIN, CRAM-MD5, NTLM, GSSAPI, XOAUTH2, OAUTHBEARER | `AUTH` accepted |
| IMAP | PLAIN, LOGIN, XOAUTH2 | login accepted |
| POP3 | USER, APOP, XOAUTH2 | login accepted |
| JMAP | basic, bearer | session fetched with the credentials |
| EWS | NTLM, Basic, Bearer | `GetFolder(Inbox)` succeeds |
| msgraph | secret, PFX, Windows certificate thumbprint, bearer token | token acquired (plus one Graph call with `--mailbox`) |
| Gmail | service account, bearer token, interactive OAuth | `GetProfile` succeeds |

## Commands

```bash
gomailtest smtp testauth --host smtp.example.com --port 587 --username user@example.com --password "..."
gomailtest imap testauth --host imap.example.com --imaps --username user@example.com --password "..."
gomailtest pop3 testauth --host pop.example.com --pop3s --username user@example.com --password "..."
gomailtest jmap testauth --host jmap.example.com --accesstoken "..."
gomailtest ews testauth --host mail.example.com --username 'CONTOSO\user' --password "..."
gomailtest msgraph testauth --tenantid "..." --clientid "..." --secret "..."
gomailtest gmail testauth --credentials sa.json --mailbox user@example.com
```

## Key flags

| Flag | Env | Protocols |
|------|-----|-----------|
| `--username`, `--password` | `…USERNAME`, `…PASSWORD` | SMTP, IMAP, POP3, JMAP, EWS |
| `--accesstoken` | `…ACCESSTOKEN` | SMTP, IMAP, POP3, JMAP, EWS |
| `--authmethod` (default `auto`) | `…AUTHMETHOD` | SMTP, IMAP, POP3, JMAP, EWS |
| `--realm`, `--kdc` | `SMTPREALM`, `SMTPKDC` | SMTP (GSSAPI) |
| `--domain` | `EWSDOMAIN` | EWS (NTLM) |
| `--mailbox` | `EWSMAILBOX` | Mailbox to act as, by [impersonation](../protocols/ews.md#impersonation) (optional) |
| `--tenantid`, `--clientid` | `MSGRAPHTENANTID`, `MSGRAPHCLIENTID` | msgraph (required) |
| `--secret` / `--pfx` + `--pfxpass` / `--thumbprint` / `--bearertoken` | `MSGRAPHSECRET`, `MSGRAPHPFX`, `MSGRAPHPFXPASS`, `MSGRAPHTHUMBPRINT`, `MSGRAPHBEARERTOKEN` | msgraph (exactly one method) |
| `--mailbox` | `MSGRAPHMAILBOX` | msgraph (optional here) |
| `--credentials` / `--bearertoken` / `--oauth` + `--oauth-credentials` | `GMAILCREDENTIALS`, `GMAILBEARERTOKEN`, `GMAILOAUTH`, `GMAILOAUTHCREDENTIALS` | Gmail (exactly one method) |
| `--mailbox` | `GMAILMAILBOX` | Gmail (required with `--credentials` or `--oauth`) |

TLS flags work as in [testconnect](testconnect.md). Use `--starttls` or implicit TLS with IMAP and POP3 so credentials are not sent in clear text. SMTP upgrades with STARTTLS automatically on ports 25, 587, 2525, 2526 and 1025, and elsewhere when the server offers `AUTH` only after STARTTLS.

## Protocol differences

- **EWS** `auto` picks Bearer if `--accesstoken` is set, NTLM if the username contains `\` or `--domain` is set, otherwise Basic.
- **msgraph** acquiring a token is the verdict, and the token's application name and roles are printed. With `--mailbox`, a `403` on the follow-up call still counts as success; `401` is a failure. A `--bearertoken` is not validated unless `--mailbox` is given. See [msgraph.md](../protocols/msgraph.md#testauth--verify-credentials).
- **Gmail** setup of service accounts and scopes is in [gmail.md](../protocols/gmail.md#setup-service-account--domain-wide-delegation).

## Log files

`_<prefix>_testauth_<date>.csv` ([prefixes and location](README.md#log-files)).

| Protocol | Columns |
|----------|---------|
| SMTP | `Action, Status, Server, Port, Connect_Address, Username, Auth_Mechanisms_Available, Auth_Method_Used, Auth_Result, TLS_Version, Cipher_Suite, Cipher_Strength, Cert_Subject, Cert_Issuer, Cert_SANs, Cert_Valid_From, Cert_Valid_To, Cert_Verification_Status, Error` |
| IMAP | `Action, Status, Server, Port, Username, Auth_Mechanisms, Auth_Method, Auth_Result, Error` |
| POP3 | `Action, Status, Server, Port, Username, Auth_Method, Auth_Result, Error` |
| JMAP | `Action, Status, Server, Port, Username, Auth_Method, API_URL, Accounts, Error` |
| EWS | `Action, Status, Server, Port, Username, AuthMethod, Response_Time_ms, Error` |
| msgraph | `Action, Status, App_Name, Assigned_Roles, Token_Expiry, Mailbox_Check, Error` |
| Gmail | `Action, Status, Mailbox, Result` (`Result` is the message count) |

## See also

[testconnect](testconnect.md) · [exportbearertoken](exportbearertoken.md) · Protocol docs: [SMTP](../protocols/smtp.md), [IMAP](../protocols/imap.md), [POP3](../protocols/pop3.md), [JMAP](../protocols/jmap.md), [EWS](../protocols/ews.md), [msgraph](../protocols/msgraph.md), [Gmail](../protocols/gmail.md)
