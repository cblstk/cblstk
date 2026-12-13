# cblstk build tasks. Plain make, no other tools needed except golangci-lint for `lint`
# (and `check`), and the optional metric tools for `metrics`.

BINARY := cblstk
DIST   := dist
PKG    := ./cmd/cblstk
ARCHES := amd64 arm64

# Static, reproducible-ish binaries. The version is read from the embedded
# build info (git tag or pseudo-version), so no -X flags are needed.
BUILD := CGO_ENABLED=0 go build -trimpath -ldflags "-s -w"

# golangci-lint v2.15, as CI pins it. Override if it is not on the PATH:
# make lint GOLANGCI_LINT=~/go/bin/golangci-lint
GOLANGCI_LINT ?= golangci-lint

# The real Go source dirs for the metric tools: never web/templates, whose
# *_templ.go files are generated.
METRIC_DIRS := -s cmd -s internal

.PHONY: generate build build-all test lint check metrics clean dev-demo

## generate: format .templ files and regenerate *_templ.go (commit the result)
generate:
	go tool templ fmt web/templates
	go tool templ generate

## build: binary for this machine, in dist/
build:
	$(BUILD) -o $(DIST)/$(BINARY) $(PKG)

## build-all: linux binaries for every target arch, in dist/
build-all: $(addprefix build-linux-,$(ARCHES))

build-linux-%:
	GOOS=linux GOARCH=$* $(BUILD) -o $(DIST)/$(BINARY)-linux-$* $(PKG)

## test: run all tests
test:
	go test ./...

## lint: gofmt and templ fmt checks, go vet, golangci-lint
lint:
	@unformatted="$$(gofmt -l .)"; \
		if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi
	go tool templ fmt -fail web/templates
	go vet ./...
	@command -v $(GOLANGCI_LINT) >/dev/null || \
		{ echo "golangci-lint not installed: https://golangci-lint.run/welcome/install/"; exit 1; }
	$(GOLANGCI_LINT) run

## check: what CI checks, before every commit: lint, generated templ code
## current, and the tests with the race detector (needs cgo and a C compiler)
check: lint
	@before="$$(cat web/templates/*_templ.go | sha256sum)"; \
		go tool templ generate >/dev/null 2>&1 || { go tool templ generate; exit 1; }; \
		if [ "$$before" != "$$(cat web/templates/*_templ.go | sha256sum)" ]; then \
			echo "generated templ code was stale and is now regenerated: review and commit it"; exit 1; fi
	go test -race ./...

## metrics: crapper, dryer and mutator on the files changed since the last
## commit (see AGENTS.md for the thresholds); a missing tool is skipped
metrics:
	@for tool in crapper dryer mutator; do \
		if command -v $$tool >/dev/null; then \
			echo "== $$tool"; $$tool --changed $(METRIC_DIRS) || exit 1; \
		else \
			echo "== $$tool not installed, skipped: https://github.com/unclebob/$$tool"; \
		fi; \
	done

## dev-demo: build fakemc (a stand-in Minecraft server), add a "demo" server
## that runs it and an "admin" user (its password is printed once) to
## ./dev-data; then run: go run ./cmd/cblstk all
DEMO := dev-data/servers/demo
dev-demo:
	mkdir -p -m 700 dev-data
	mkdir -p dev-data/bin $(DEMO)
	go build -o dev-data/bin/fakemc ./internal/runner/testdata/fakemc
	touch $(DEMO)/server.jar
	@if go run $(PKG) server list -data dev-data | grep -qw demo; then \
		echo "demo server already added"; \
	else \
		go run $(PKG) server add -data dev-data -name demo -jar server.jar \
			-java $(CURDIR)/dev-data/bin/fakemc -mem 512; \
	fi
	@if go run $(PKG) user list -data dev-data | grep -qw admin; then \
		echo "admin user already added (new password: go run $(PKG) user passwd -data dev-data -name admin)"; \
	else \
		go run $(PKG) user add -data dev-data -name admin -admin; \
	fi

## clean: remove build output
clean:
	rm -rf $(DIST)
