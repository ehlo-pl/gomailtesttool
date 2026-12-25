# Build Instructions

## Prerequisites

1. **Go 1.27+**: [Download Go](https://golang.org/dl/)
2. **Git**: [Download Git](https://git-scm.com/downloads)

## Quick Build (All Tools)

```powershell
# Build all tools at once
.\src\build-all.ps1
```

This creates `bin/gomailtest.exe`.

## Primary Binary

The main binary is `gomailtest`. All protocol commands live under it.

The Go module is in `src/`, so `go` commands run from the repository root need `-C src`. Paths after it, such as `../bin`, are relative to `src/`.

```powershell
# Standard build
go -C src build -o ../bin/gomailtest.exe ./cmd/gomailtest

# Optimized build (recommended for production)
go -C src build -ldflags="-s -w" -o ../bin/gomailtest.exe ./cmd/gomailtest
```

## Cross-Platform Builds

### Build for Linux

```powershell
$env:GOOS="linux"; $env:GOARCH="amd64"
go -C src build -ldflags="-s -w" -o ../bin/gomailtest ./cmd/gomailtest
Remove-Item Env:\GOOS; Remove-Item Env:\GOARCH
```

**Note:** Windows Certificate Store authentication (`--thumbprint` flag) is only available on Windows builds.

### Build for macOS

```powershell
# Intel
$env:GOOS="darwin"; $env:GOARCH="amd64"
go -C src build -ldflags="-s -w" -o ../bin/gomailtest ./cmd/gomailtest
Remove-Item Env:\GOOS; Remove-Item Env:\GOARCH

# Apple Silicon
$env:GOOS="darwin"; $env:GOARCH="arm64"
go -C src build -ldflags="-s -w" -o ../bin/gomailtest ./cmd/gomailtest
Remove-Item Env:\GOOS; Remove-Item Env:\GOARCH
```

## Project Structure

```
gomailtesttool/
├── bin/                          # Build output directory
├── src/                          # Go module root
│   ├── cmd/
│   │   └── gomailtest/           # Unified CLI entry point
│   ├── internal/
│   │   ├── common/               # Shared packages (bootstrap, logger, version, validation)
│   │   ├── protocols/            # Protocol implementations (Cobra commands + logic)
│   │   │   ├── imap/
│   │   │   ├── jmap/
│   │   │   ├── msgraph/
│   │   │   ├── pop3/
│   │   │   └── smtp/
│   │   ├── imap/protocol/        # IMAP wire protocol
│   │   ├── jmap/protocol/        # JMAP types and session parsing
│   │   ├── pop3/protocol/        # POP3 wire protocol
│   │   └── smtp/                 # SMTP protocol, TLS, Exchange detection
│   ├── go.mod
│   └── build-all.ps1            # Build script for all binaries
├── docs/protocols/               # Per-protocol documentation
└── Makefile
```

## Verification

```powershell
# Check version
.\bin\gomailtest.exe --version

# Show available protocols
.\bin\gomailtest.exe --help
```

## Run Without Building

```powershell
# Run directly
go -C src run ./cmd/gomailtest smtp testconnect --host smtp.example.com --port 25

go -C src run ./cmd/gomailtest msgraph getinbox \
    --tenantid "..." --clientid "..." --secret "..." --mailbox "user@example.com"
```

## Run Tests

```powershell
# Run all tests
go -C src test ./...

# Run tests with coverage
go -C src test -cover ./...

# Run tests for a specific protocol
go -C src test ./internal/protocols/smtp/
go -C src test ./internal/smtp/protocol/
```

## Code Linting

```powershell
go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest
cd src
golangci-lint run
```

## Protocol-Subset Builds

By default, `go build` compiles **all** protocols into the binary. You can produce
a smaller binary containing only the protocols you need by using Go build tags.

### How it works

A special `custom` meta-tag enables selective compilation. Each protocol has its
own build constraint (`smtp || !custom`, `imap || !custom`, etc.), so:

- **No tags** (default): every protocol is included.
- **`-tags custom`**: only protocols whose tag is explicitly listed are included.

Valid protocol tags: `smtp`, `imap`, `pop3`, `jmap`, `ews`, `gmail`, `msgraph`

> The `devtools` and `serve` sub-commands are always compiled in regardless of
> the protocol selection.

### Using Make

```bash
# SMTP + IMAP + POP3 → bin/gomailtest-smtp-imap-pop3
make build-custom PROTOCOLS="smtp imap pop3"

# SMTP only → bin/gomailtest-smtp
make build-smtp-only

# Microsoft Graph only → bin/gomailtest-msgraph
make build-msgraph-only

# SMTP + IMAP + POP3 standard subset → bin/gomailtest-smtp-imap-pop3
make build-standard-only
```

### Using PowerShell

```powershell
# SMTP + IMAP only → bin/gomailtest-smtp-imap.exe
.\src\build-all.ps1 -Protocols "smtp imap"

# Microsoft Graph + Gmail → bin/gomailtest-msgraph-gmail.exe
.\src\build-all.ps1 -Protocols "msgraph gmail"
```

### Direct `go build`

```bash
# SMTP + JMAP + EWS
go -C src build -tags "custom smtp jmap ews" -ldflags="-s -w" -trimpath \
    -o ../bin/gomailtest-smtp-jmap-ews ./cmd/gomailtest
```

### Binary naming convention

The output binary is named `gomailtest-<protocol1>-<protocol2>-...` (protocols
in the order provided). The default full build keeps the name `gomailtest`.

## Build Flags Explained

| Flag | Description |
|------|-------------|
| `-o <file>` | Output executable name |
| `-ldflags="-s -w"` | Strip debug info and symbol table (~31% smaller binary) |
| `-trimpath` | Remove source paths for reproducible builds (~0.3% additional reduction) |
| `-v` | Verbose build output |
| `-race` | Enable race detector (development only) |

## Binary Size Optimization

The build is optimized for size and reproducibility:
- **Current size:** ~55 MB (stripped + trimpath)
- **Unstripped size:** ~80 MB (for comparison)
- **Size reduction:** ~31% via stripping debug symbols

Sizes of the release variants, version 4.3.19, Windows amd64, `-trimpath -ldflags="-s -w"` (1 MB = 1,000,000 bytes; other platforms differ somewhat):

| Build | Tags | Size |
|-------|------|------|
| Full | none | 55.2 MB |
| Exchange | `custom,ews,msgraph` | 54.1 MB |
| SMTP, POP3, IMAP, JMAP | `custom,smtp,pop3,imap,jmap` | 30.1 MB |
| Gmail | `custom,gmail` | 29.5 MB |

Leaving out `msgraph` saves the most, about 25 MB. The [message queue](queue.md) added about 5 MB in 4.3.19 (the full build was 50.4 MB before), mostly for the SQLite driver, which is part of every variant.

> **Check the size after changing Microsoft Graph code.** A type that holds a `*msgraphsdk.GraphServiceClient` and is used through an interface can make the linker keep every method of the Graph SDK. That once made the full build 137 MB. Hold `abstractions.RequestAdapter` instead, as `queueSender` in `src/internal/protocols/msgraph/queue.go` does.

For an earlier detailed analysis, see [BINARY_OPTIMIZATION_REPORT.md](cr-results/BINARY_OPTIMIZATION_REPORT.md).

### Why These Sizes?

The tool integrates 8 email protocols (SMTP, IMAP, POP3, JMAP, Gmail API, Microsoft Graph, EWS) plus cloud SDKs:
- Microsoft Graph SDK + Azure SDK: ~12-18% of binary
- Google APIs + gRPC: ~10-15% of binary
- SQLite driver (message queue): ~7%
- Protocol libraries and authentication (OAuth, Kerberos, NTLM): ~15-20%
- Standard library and utilities: ~30-40%

All dependencies are necessary for functionality. Further reduction would require sacrificing features.

## Troubleshooting

**"go: command not found"**
- Ensure Go is installed and in your PATH (`go version` to verify)

**"package X is not in GOROOT"**
- Run `go -C src mod download` from project root
- Ensure Go 1.27 or later

**"Access Denied" on Windows**
- Close any running instances of the tool
- Build to a different output path temporarily

**Module cache issues:**
```powershell
go clean -modcache
go -C src mod download
```

## Additional Resources

- [README.md](../README.md) — Overview and quick start
- [docs/protocols/](protocols/) — Per-protocol documentation
- [SECURITY.md](../.github/SECURITY.md) — Security best practices
- [RELEASE.md](RELEASE.md) — Release and versioning policy

                          ..ooOO END OOoo..
