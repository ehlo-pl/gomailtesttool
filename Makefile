BINARY := bin/gomailtest
DMARC_BINARY := bin/dmarcanalyzer
TMF_BINARY := bin/testmailflow
WARMUP_BINARY := bin/warmingup
HYB_BINARY := bin/hybridtest
ifeq ($(OS),Windows_NT)
  BINARY := bin/gomailtest.exe
  DMARC_BINARY := bin/dmarcanalyzer.exe
  TMF_BINARY := bin/testmailflow.exe
  WARMUP_BINARY := bin/warmingup.exe
  HYB_BINARY := bin/hybridtest.exe
endif

VERSION := $(shell grep -oP 'Version = "\K[^"]+' src/internal/common/version/version.go 2>/dev/null || echo unknown)

# All known protocol tags (used as default for build-custom)
ALL_PROTOCOLS := smtp imap pop3 jmap ews gmail msgraph

# For protocol-subset builds: override on the command line, e.g.
#   make build-custom PROTOCOLS="smtp imap pop3"
PROTOCOLS ?= $(ALL_PROTOCOLS)
PROTO_SUFFIX := $(shell echo $(PROTOCOLS) | tr ' ' '-')
ifeq ($(OS),Windows_NT)
  BINARY_CUSTOM := bin/gomailtest-$(PROTO_SUFFIX).exe
else
  BINARY_CUSTOM := bin/gomailtest-$(PROTO_SUFFIX)
endif

.PHONY: build build-all build-dmarc build-tmf build-warmup build-hybrid build-verbose build-custom build-smtp-only build-msgraph-only build-standard-only test integration-test clean help

build: ## Build the gomailtest binary with all protocols (optimized for size & reproducibility)
	go -C src build -ldflags="-s -w" -trimpath -o ../$(BINARY) ./cmd/gomailtest
	@echo "Built $(BINARY) — version $(VERSION)"

build-dmarc: ## Build the dmarcanalyzer binary (src/apps/DMARCanalyzer)
	go -C src build -ldflags="-s -w" -trimpath -o ../$(DMARC_BINARY) ./apps/DMARCanalyzer/cmd/dmarcanalyzer
	@echo "Built $(DMARC_BINARY) — version $(VERSION)"

build-tmf: ## Build the testmailflow binary (src/apps/TestMailFlow)
	go -C src build -ldflags="-s -w" -trimpath -o ../$(TMF_BINARY) ./apps/TestMailFlow/cmd/testmailflow
	@echo "Built $(TMF_BINARY) — version $(VERSION)"

build-warmup: ## Build the warmingup binary (src/apps/warmingup)
	go -C src build -ldflags="-s -w" -trimpath -o ../$(WARMUP_BINARY) ./apps/warmingup/cmd/warmingup
	@echo "Built $(WARMUP_BINARY) — version $(VERSION)"

build-hybrid: ## Build the hybridtest binary (src/apps/HybridTest)
	go -C src build -ldflags="-s -w" -trimpath -o ../$(HYB_BINARY) ./apps/HybridTest/cmd/hybridtest
	@echo "Built $(HYB_BINARY) — version $(VERSION)"

build-all: build build-dmarc build-tmf build-warmup build-hybrid ## Build gomailtest, dmarcanalyzer, testmailflow, warmingup and hybridtest

build-verbose: ## Build the gomailtest binary with verbose output
	go -C src build -v -ldflags="-s -w" -trimpath -o ../$(BINARY) ./cmd/gomailtest
	@echo "Built $(BINARY) — version $(VERSION)"

build-custom: ## Build a subset binary; set PROTOCOLS="smtp imap ..." to choose protocols
	go -C src build -tags "custom $(PROTOCOLS)" -ldflags="-s -w" -trimpath -o ../$(BINARY_CUSTOM) ./cmd/gomailtest
	@echo "Built $(BINARY_CUSTOM) — protocols: $(PROTOCOLS) — version $(VERSION)"

build-smtp-only: ## Build a binary with SMTP protocol only
	$(MAKE) build-custom PROTOCOLS=smtp

build-msgraph-only: ## Build a binary with Microsoft Graph protocol only
	$(MAKE) build-custom PROTOCOLS=msgraph

build-standard-only: ## Build a binary with SMTP, IMAP, and POP3 protocols only
	$(MAKE) build-custom PROTOCOLS="smtp imap pop3"

test: ## Run unit tests
	go -C src test ./...

integration-test: build ## Run MS Graph integration tests (requires MSGRAPH* env vars)
	@sh scripts/check-integration-env.sh
	go -C src test -tags integration -v -timeout 120s ./tests/integration/

clean: ## Remove build artifacts
	rm -f $(BINARY) $(DMARC_BINARY) $(TMF_BINARY) $(WARMUP_BINARY) bin/gomailtest-*

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*##' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*##"}; {printf "  %-20s %s\n", $$1, $$2}'
