# AGENTS.md

Instructions for AI coding agents and contributors. This file is the single source of truth: tool-specific files such as `CLAUDE.md` only point here. Put new rules here, not there.

## Project

`gomailtest` is a CLI for testing mail infrastructure (SMTP, IMAP, POP3, JMAP, EWS, Microsoft Graph, Gmail) with an HTTP/MCP server (`serve`) and a persistent message queue. Four applications in `src/apps/` build on the same code. Go module `github.com/ehlo-pl/gomailtesttool`; the module root is `src/`, and the Go version is in `src/go.mod`. Everything is pure Go without CGO and must build for Windows, Linux and macOS.

| Path | Contents |
|------|----------|
| `src/cmd/gomailtest/` | Entry point; one `protocols_<name>.go` per protocol, selected by build tags |
| `src/internal/protocols/<name>/` | Protocol implementations |
| `src/internal/common/` | Shared packages: logging, sending, fetching, TLS, validation, ... |
| `src/internal/queue/`, `src/internal/queuecmd/`, `src/internal/backends/` | Message queue and its workers |
| `src/internal/serve/` | HTTP and MCP server |
| `src/internal/webui/` | Web interface of the server; list every new protocol action there |
| `src/apps/<name>/` | Applications, each with its own `cmd/` and `internal/` |

[docs/ARCHITECTURE_DIAGRAM.md](docs/ARCHITECTURE_DIAGRAM.md) has the details, including which package may import which.

## Commands

```
make build             # bin/gomailtest (.exe on Windows), all protocols
make build-all         # also the four applications
make test              # go -C src test ./...
go -C src vet ./...
```

- Run `go` commands in `src/`, or with `go -C src`; there is no Go module in the repository root. Package paths in this file and in the documentation, such as `internal/common/security`, are relative to `src/`.
- Windows without make: `.\src\build-all.ps1`. On a branch named `b<version>` it raises the version in `version.go` to match.
- The integration tests (`go -C src test -tags integration -v ./tests/integration/`, after a build) send real mail through Microsoft Graph and need the `MSGRAPH*` variables. Do not run them unless asked.
- After changing imports, build tags or shared code, also build the release variants: `-tags custom,smtp,pop3,imap,jmap`, `-tags custom,ews,msgraph`, `-tags custom,gmail`.
- After changing files with build constraints: `GOOS=linux go -C src vet ./...`.
- CI runs golangci-lint with the default linters (`.golangci.yml`).

## Rules for code

- **Settings:** flag, then environment variable, then config file, then default. A new flag needs its environment binding in `BindEnvs`, and its help text names the variable.
- **Consistency:** protocols share flag names, exit codes and behaviour. If you fix a fault in one protocol, check the others.
- **Exit codes:** 0 = success, 1 = failure, 75 = message queued but not delivered. An action that failed for some messages returns an error.
- **Output:** `--quiet` and `--oneline` must keep working. In MCP stdio mode, standard output belongs to the protocol. Senders and fetchers used by the apps print nothing.
- **Secrets:** never in logs, CSV files, error texts or the queue. Mask them with `internal/common/security`. An error that contains a proxy URL reveals its password.
- **Input:** validate addresses, header names and search terms (`internal/common/validation`, `internal/common/email`). Treat data from servers and messages as untrusted, also in file names and terminal output.
- **Files:** write exported messages with `export.WriteUnique`; delete an original only after its copy is saved.
- **Sending errors:** attach a `send.Verdict`. If it is not certain that the server refused the message, the verdict is `Temporary`, because sending again could deliver it twice.
- **Network:** pass the context through and set time limits on every read.
- **Applications:** follow the rules for companion applications in [src/apps/README.md](src/apps/README.md#rules-for-applications-built-on-gomailtesttool).

Follow [SECURITY.md](.github/SECURITY.md) for the threat model.

## Tests

- Add a regression test for every fixed bug. Test files are next to the code.
- Tests use fake servers in the test process and never contact real services.
- Use invented data only, such as `user@example.com`.

## Documentation

A change that users notice includes its documentation:

- `docs/protocols/<name>.md`, `docs/actions/<action>.md`, `docs/queue.md`, or the README of the application
- examples in `docs/config-examples/` and `docs/env-examples/` for new settings
- `docs/ChangeLog/<version>.md`
- `docs/ARCHITECTURE_DIAGRAM.md` if packages, commands or build steps change

## Versions and Git

- The version is only in `src/internal/common/version/version.go`. See [docs/RELEASE.md](docs/RELEASE.md).
- Work happens on branches named `b<version>`, for example `b4.3.19`, and is merged into `main` by pull request.
- Do not commit, push, tag or publish unless asked. Pushing a tag `v*` starts a release.
- Line endings are mixed in working copies. Keep those of the file you edit.
