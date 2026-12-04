APP      := webbench
DIST_DIR := dist

GO       ?= go
CGO      := CGO_ENABLED=0
TAGS     := -tags "osusergo,netgo"
LDFLAGS  := -s -w
GOFLAGS  := -trimpath -buildvcs=false

LINUX_LDFLAGS := $(LDFLAGS) -extldflags "-static"

TARGETS := \
	$(DIST_DIR)/$(APP)-linux-amd64 \
	$(DIST_DIR)/$(APP)-linux-arm64 \
	$(DIST_DIR)/$(APP)-darwin-amd64 \
	$(DIST_DIR)/$(APP)-darwin-arm64

.PHONY: all build linux macos darwin test clean help FORCE

FORCE:

all: linux macos ## Build optimized binaries for all Linux and macOS architectures

build: ## Build optimized binary for the current host platform
	@mkdir -p $(DIST_DIR)
	$(CGO) $(GO) build $(GOFLAGS) $(TAGS) -ldflags '$(LDFLAGS)' -o $(DIST_DIR)/$(APP) .

linux: $(DIST_DIR)/$(APP)-linux-amd64 $(DIST_DIR)/$(APP)-linux-arm64 ## Build statically linked Linux binaries (amd64, arm64)

macos: $(DIST_DIR)/$(APP)-darwin-amd64 $(DIST_DIR)/$(APP)-darwin-arm64 ## Build optimized macOS binaries (amd64, arm64)

darwin: macos ## Alias for macos

# Linux: CGO_ENABLED=0 + osusergo,netgo produces fully statically linked, stripped ELF binaries
$(DIST_DIR)/$(APP)-linux-%: FORCE
	@mkdir -p $(DIST_DIR)
	$(CGO) GOOS=linux GOARCH=$* $(GO) build $(GOFLAGS) $(TAGS) -ldflags '$(LINUX_LDFLAGS)' -o $@ .

# macOS: CGO_ENABLED=0 produces stripped pure-Go Mach-O binaries (links only Apple's libSystem)
$(DIST_DIR)/$(APP)-darwin-%: FORCE
	@mkdir -p $(DIST_DIR)
	$(CGO) GOOS=darwin GOARCH=$* $(GO) build $(GOFLAGS) $(TAGS) -ldflags '$(LDFLAGS)' -o $@ .

test: ## Run Go test suite
	$(GO) test ./...

clean: ## Remove build artifacts
	rm -rf $(DIST_DIR) $(APP) $(APP)-darwin-* $(APP)-linux-*

help: ## Show available make targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)
