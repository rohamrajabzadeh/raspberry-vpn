# Resberry VPN — build and development tasks.
BINARY      := resberryd
PKG         := github.com/rohamrajabzadeh/raspberry-vpn
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT      := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)

# The engine versions the gateway is validated with. install.sh pins the same
# versions together with their SHA-256 checksums; change them in both places.
SINGBOX_VER := 1.12.9
XRAY_VER    := 24.12.31

LDFLAGS     := -s -w \
  -X $(PKG)/internal/version.Version=$(VERSION) \
  -X $(PKG)/internal/version.Commit=$(COMMIT) \
  -X $(PKG)/internal/version.SingboxVersion=$(SINGBOX_VER) \
  -X $(PKG)/internal/version.XrayVersion=$(XRAY_VER)

TOOLS_DIR   := .tools
DIST        := dist

.PHONY: all build build-linux release check fmt vet test test-integration \
        web-install web-dev web-build dev tools clean

all: check build

## Build the daemon for this machine.
build: web-build
	@mkdir -p bin
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/resberryd

## Cross-compile the Linux binaries (arm64 for the Pi, amd64 for PCs).
build-linux: web-build
	@mkdir -p bin
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY)-linux-arm64 ./cmd/resberryd
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY)-linux-amd64 ./cmd/resberryd

## Assemble the files a GitHub release needs: binaries + SHA256SUMS.
release: build-linux
	@mkdir -p $(DIST)
	cp bin/$(BINARY)-linux-arm64 bin/$(BINARY)-linux-amd64 $(DIST)/
	cd $(DIST) && shasum -a 256 $(BINARY)-linux-arm64 $(BINARY)-linux-amd64 > SHA256SUMS
	@echo "release files in $(DIST)/:" && ls -l $(DIST)

## The local gate: formatting, vet, tests, panel type-check.
check: fmt vet test
	cd web && npx tsc --noEmit -p .

fmt:
	@test -z "$$(gofmt -l cmd internal)" || (echo "gofmt needed:"; gofmt -l cmd internal; exit 1)

vet:
	go vet ./...

test:
	go test ./...

## Tests that run the real engine binaries from .tools/ (see `make tools`).
test-integration: tools
	RESBERRY_TOOLS=$(abspath $(TOOLS_DIR)) go test -tags=integration ./internal/core/ -run Integration -v

## Fetch the pinned sing-box and Xray for this machine into .tools/.
tools:
	./tools/fetch-engines.sh $(SINGBOX_VER) $(XRAY_VER) $(TOOLS_DIR)

web-install:
	cd web && npm ci

## Panel dev server with hot reload (proxies the API to a running `make dev`).
web-dev:
	cd web && npm run dev

## Build the panel into internal/api/dist, which the Go binary embeds.
web-build:
	@if [ -d web/node_modules ]; then cd web && npm run build; \
	else echo "web/node_modules missing: using the committed panel build (run 'make web-install' to rebuild it)"; fi

## Run the whole gateway against a fake device: http://127.0.0.1:4000
dev: build
	RESBERRY_MOCK=1 ./bin/$(BINARY) serve --config /nonexistent

clean:
	go clean
	@echo "remove bin/ and $(DIST)/ by hand if you want a completely clean tree"
