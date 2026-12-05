GOBIN := $(shell go env GOPATH)/bin
export PATH := $(PATH):$(GOBIN)

.PHONY: build test lint golden-update vet ci clean demo e2e web-e2e

build:
	go build -o bin/gummi ./cmd/gummi
	go build -tags pin ./...

test:
	go test ./...

vet:
	go vet ./...

lint: vet
	golangci-lint run --timeout=5m

# Regenerate golden files for snapshot tests. Only packages that import
# x/exp/golden define the -update flag.
golden-update:
	go test ./internal/domain/... -update
	go test ./internal/threadfold/... -update
	go test ./internal/ui/... -update
	go test ./internal/webapi/... -update

ci: build test lint

# Create a throwaway workspace to try gummi in.
demo: build
	./scripts/demo.sh

# Drive the real TUI end-to-end in a tmux PTY (needs tmux).
e2e: build
	./scripts/e2e.sh

# Drive gummi web in headless Chromium with Playwright (needs Node 22 and
# python3). ARGS passes through, e.g. make web-e2e ARGS=--project=harness
web-e2e: build
	GUMMI_E2E_BIN=$(CURDIR)/bin/gummi ./scripts/web-e2e.sh $(ARGS)

clean:
	rm -rf bin
	rm -f results/*.snap;

.PHONY: build-snap try-snap
build-snap: clean
	set -e; ./scripts/build-snap.sh

try-snap: build-snap
	set -e; \
	snapfile=$$(ls results/gummi-agent_*.snap | head -n1); \
	sudo snap install --dangerous "$$snapfile"; \
	snap run gummi version
