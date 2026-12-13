# hybridtest — Exchange hybrid test suite

`hybridtest` tests an Exchange hybrid deployment (Exchange Server on-premises
plus Exchange Online) **the way users see it**. It needs only test mailboxes:
no Exchange admin rights, no PowerShell modules, no access to the servers. Use
it when another team runs the hybrid and you need evidence of what works and
what does not, for example after a CU, a certificate renewal or a connector
change.

It is one binary with no runtime dependencies, built on the gomailtest
protocol code (EWS for on-premises mailboxes, Microsoft Graph for Exchange
Online mailboxes). See `migration/4.4.0_ExchSE_EXO_hybrid_test.md` for the
design and the manual runbook.

## What it tests

| Suite | Test ID | What | Pass |
|---|---|---|---|
| discovery | `discovery.onprem.<mb>` | Autodiscover (SOAP) of an on-premises mailbox, with its own credentials | EWS URL returned |
| discovery | `discovery.cloud.<mb>` | Autodiscover of a cloud mailbox **through on-premises**, then Autodiscover v2 at Exchange Online | On-premises answers `RedirectAddress` (the target address) and Exchange Online returns its EWS URL |
| access | `access.<mb>` | Logon to every mailbox (EWS GetFolder / Graph list messages / IMAP, POP3, Gmail logon) | Logon works |
| mailflow | `mailflow.<from>-to-<to>` | A probe message is sent and looked for in Inbox **and** Junk Email of the target | Arrived in Inbox before `timeout`; on cross-premises routes `X-MS-Exchange-Organization-AuthAs` is `Internal` and the expected headers are present |
| freebusy | `freebusy.<viewer>-sees-<owner>` | An appointment is created in the owner's calendar, the viewer asks for free/busy, the appointment is deleted | The slot is Busy; on cross-premises tests the detail level matches `expect.freebusy_detail` |

Routes generated from `mailboxes:`:

- **hybrid (cross-premises)**: every on-premises mailbox → first cloud mailbox,
  every cloud mailbox → first on-premises mailbox; free/busy in both directions.
- **baseline**: with two mailboxes on a side, the same test inside that side.
  If the baseline passes and the hybrid test fails, the problem is the hybrid
  (connectors, organization relationship / OAuth), not the mailbox or server.
- **Internet**: first on-premises and first cloud mailbox → each `external`
  mailbox, and `mailflow.inbound.endpoint` (SMTP) → both.

Status: **PASS**, **WARN** (works but degraded: late mail, `AuthAs` header
missing, wrong free/busy detail level, Autodiscover `RedirectUrl` instead of
`RedirectAddress`), **FAIL**, **SKIP**.

Exit code: `0` all passed, `1` warnings, `2` failures (or a config error).

### What a failure usually means

| Symptom | Likely cause (for the hybrid team) |
|---|---|
| `discovery.cloud.*` FAIL: no redirect | Remote mailbox object missing/wrong `RemoteRoutingAddress`, or Autodiscover not answered by on-premises |
| `mailflow.op*-to-cl*` WARN/FAIL `AuthAs Anonymous` | Mail reaches EXO but not through the hybrid inbound connector (TLS certificate name / connector scoping); probes may be treated as external, land in Junk |
| `mailflow.cl*-to-op*` late or lost | Outbound connector to on-premises, the on-premises receive connector, or the TLS certificate |
| `freebusy.cl*-sees-op*` FAIL, baseline OK | EXO → on-premises: organization relationship / IntraOrganizationConnector, OAuth (`Test-OAuthConnectivity`), EWS external URL, published firewall rules |
| `freebusy.op*-sees-cl*` FAIL, baseline OK | On-premises → EXO: on-premises OAuth / organization relationship to EXO, outbound proxy from the Exchange servers |
| Free/busy WARN detail level | `FreeBusyAccessLevel` of the organization relationship differs from what you expect |

## Requirements

- **On-premises:** an AD account and password for every on-premises test
  mailbox (EWS with NTLM or Basic). No impersonation is used.
- **Exchange Online:** an app registration with **application** permissions
  `Mail.Send`, `Mail.ReadWrite` and `Calendars.ReadWrite`, scoped to the test
  mailboxes (RBAC for Applications or an application access policy), with a
  certificate (thumbprint / PFX) or a secret.
- Optional: an Internet mailbox (IMAP, POP3, Gmail, …) and an outside SMTP
  submission account for the Internet tests.

## Quick start

```bash
cp docs/config-examples/hybridtest.yaml hybrid.yaml        # edit hosts, mailboxes, app registration
```

```powershell
$env:HYB_OP1_PASSWORD = Read-Host -AsSecureString | ConvertFrom-SecureString -AsPlainText
.\hybridtest.exe validate --config hybrid.yaml --connect   # config check + logon to every mailbox
.\hybridtest.exe list     --config hybrid.yaml             # the tests that will run
.\hybridtest.exe run      --config hybrid.yaml             # everything
.\hybridtest.exe run      --config hybrid.yaml --suite freebusy
.\hybridtest.exe run      --config hybrid.yaml --test "mailflow.op1-*" --out C:\hybrid\run2
```

Secrets are read from environment variables (`${NAME}` in the YAML); they are
never accepted on the command line and are masked in all output.

## Commands and flags

| Command | Purpose |
|---|---|
| `validate [--connect]` | Load and check the config, print the (masked) endpoints and settings; `--connect` also logs on to every mailbox |
| `list [--suite …] [--test …]` | Print the test IDs |
| `run [--suite …] [--test …] [--out DIR]` | Run the tests and write the reports |

| Flag | Env | Meaning |
|---|---|---|
| `--config` | `HYBCONFIG` | YAML config file |
| `--out` | `HYBOUT` | Report directory (default `hybridtest-<yyyymmdd-hhmmss>`) |
| `--suite` | | `discovery`, `access`, `mailflow`, `freebusy` or `all`; repeatable or comma-separated |
| `--test` | | Test ID, `prefix*`, or suite name; repeatable |
| `--verbose`, `--loglevel` | `HYBVERBOSE`, `HYBLOGLEVEL` | Logging (to stderr and `<out>/run.log`) |

Global settings can also go in a `hybridtest:` section of the config file.

## Reports

`run` writes to the `--out` directory:

- `results.json` — every result with steps, timings and evidence (Autodiscover
  settings, delivery headers, free/busy answers)
- `junit.xml` — for Azure DevOps / GitHub / Jenkins test result views
  (FAIL = failure, SKIP = skipped, WARN = passed with `WARN:` in system-out)
- `report.html` — a self-contained page to attach to a ticket
- `run.log` — the log

## Side effects

- Mail flow: one probe message per route (subject `[TMF] …`, the same probe
  format as testmailflow). With `mailflow.delete: true` (default) the probes
  are deleted after the check; from EWS mailboxes they go to Deleted Items.
  A copy stays in Sent Items of a Graph sender.
- Free/busy: one appointment per owner mailbox, subject
  `hybridtest free/busy <token>`, shown as Busy, **no invitations, no
  reminder**, about `freebusy.offset` (default 26 h) ahead. It is deleted
  when the test ends, also on failure or Ctrl+C.

## Config reference

See [`docs/config-examples/hybridtest.yaml`](../../docs/config-examples/hybridtest.yaml)
for a commented example.

| Key | Default | Meaning |
|---|---|---|
| `endpoints.<name>` | | gomailtest flag names; `protocol` is `ews`, `msgraph`, `imap`, `pop3`, `gmail` or `smtp`; `address` sets the SMTP address when `username` is `DOMAIN\user` |
| `mailboxes.onprem` | required | EWS endpoints |
| `mailboxes.cloud` | required | msgraph endpoints |
| `mailboxes.external` | | imap, pop3, gmail, msgraph or ews endpoints |
| `expect.freebusy_detail` | `""` | `AvailabilityOnly` or `LimitedDetails`; empty records the level without judging |
| `expect.auth_as` | `Internal` | Required `X-MS-Exchange-Organization-AuthAs` on cross-premises probes; empty records only |
| `expect.not_junk` | `true` | A probe in Junk Email fails |
| `expect.headers` | | `Header-Name: substring` that cross-premises probes must carry (`""` = present) |
| `mailflow.timeout` / `warn_after` / `poll` | `15m` / `5m` / `30s` | |
| `mailflow.delete` | `true` | Delete probes after the check |
| `mailflow.inbound.endpoint` / `from` | | SMTP endpoint (outside the organization) for Internet → organization tests |
| `freebusy.offset` / `duration` | `26h` / `30m` | Seed appointment slot |
| `freebusy.attempts` / `wait` | `3` / `20s` | Retries (free/busy answers are cached) |
| `discovery.cloud_host` | `outlook.office365.com` | Autodiscover v2 host for the redirect check |
| `suites` | all | Default suites for `run` |

## Limits

- Black-box only: it shows *that* something is broken and on which path, not
  the server-side configuration. The hybrid team can confirm with
  `Test-OAuthConnectivity`, `Get-OrganizationRelationship`,
  `Get-IntraOrganizationConnector` and message trace.
- Meetings (cross-premises invite / accept) and MailTips are not tested yet.

## Code layout

```
apps/HybridTest/
  cmd/hybridtest/         main
  internal/cli/           cobra commands: run, list, validate
  internal/config/        YAML plan: endpoints, mailboxes, expect, mailflow, freebusy
  internal/suite/         test runner and the discovery, access, mailflow, freebusy suites
  internal/backend/       maps endpoints onto internal/protocols (EWS, Graph, SMTP, IMAP, POP3, Gmail)
  internal/report/        console text, results.json, junit.xml, report.html
```
