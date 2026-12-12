# teststarttls

Performs the TLS upgrade and reports TLS version, cipher suite, certificate chain, names, expiry and warnings. Only the protocols with an explicit TLS upgrade have it: SMTP and IMAP (`STARTTLS`) and POP3 (`STLS`).

## Commands

```bash
# Explicit TLS
gomailtest smtp teststarttls --host smtp.example.com --port 587
gomailtest imap teststarttls --host imap.example.com --port 143
gomailtest pop3 teststarttls --host pop.example.com --port 110

# Implicit TLS: same diagnostics on the TLS port
gomailtest smtp teststarttls --host smtp.example.com --smtps
gomailtest imap teststarttls --host imap.example.com --imaps
gomailtest pop3 teststarttls --host pop.example.com --pop3s
```

## Key flags

| Flag | Env | Meaning |
|------|-----|---------|
| `--host`, `--port` | `SMTPHOST`, `SMTPPORT`, `IMAPHOST`, `IMAPPORT`, `POP3HOST`, `POP3PORT` | Server |
| `--smtps` / `--imaps` / `--pop3s` | `SMTPSMTPS`, `IMAPIMAPS`, `POP3POP3S` | Test implicit TLS instead |
| `--tlsversion` | `…TLSVERSION` | Use exactly this TLS version: `1.2` or `1.3` |
| `--skipverify` | `…SKIPVERIFY` | Continue past certificate errors |
| `--address` | `…ADDRESS` | Test one server behind a load balancer |

`smtp teststarttls` refuses `--no-starttls` unless `--smtps` is set.

## Log files

`_<prefix>_teststarttls_<date>.csv`, prefix `smtptool`, `imaptool` or `pop3tool` ([location](README.md#log-files)). The SMTP columns are `Action, Status, Server, Port, Connect_Address, STARTTLS_Available, TLS_Version, Cipher_Suite, Cert_Subject, Cert_Issuer, Cert_Valid_From, Cert_Valid_To, Cert_SANs, Verification_Status, Warnings, Error`. IMAP uses the same columns; POP3 has `STLS_Available` in place of `STARTTLS_Available`.

## See also

[testconnect](testconnect.md) · [SMTP](../protocols/smtp.md#teststarttls--comprehensive-tls-diagnostics) · [IMAP](../protocols/imap.md#teststarttls--tlscertificate-diagnostics) · [POP3](../protocols/pop3.md#teststarttls--tlscertificate-diagnostics)
