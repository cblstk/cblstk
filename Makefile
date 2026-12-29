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

# make metrics checks the Go files the branch added or changed since this ref,
# committed or not. Override for another base: make metrics METRICS_BASE=<ref>
METRICS_BASE ?= origin/main

# Those files, as paths: hand-written source under cmd/ and internal/ only, so
# no tests and no generated *_templ.go. The tools' own --changed reads git
# status, which sees nothing once the work is committed.
METRIC_FILES = $(shell { git diff --name-only --diff-filter=AM $(METRICS_BASE) -- cmd internal; \
	git ls-files --others --exclude-standard -- cmd internal; } | \
	grep '\.go$$' | grep -v -e '_test\.go$$' -e '_templ\.go$$' | sort -u)

.PHONY: generate deploy build build-all test lint check metrics clean dev-demo dev-systemd icons

## generate: format .templ files and regenerate *_templ.go (commit the result)
generate:
	go tool templ fmt web/templates
	go tool templ generate

## deploy: regenerate the systemd units, polkit rule and sysusers file in
## deploy/ with cblstk units (commit the result; a test checks it is current)
deploy:
	mkdir -p deploy
	go run $(PKG) units -out deploy

## icons: cut the icon font anew after a change of symbols.txt, from the font
## SYMBOLS (see web/static/fonts/README.md)
FONTS := web/static/fonts
icons:
	@test -n "$(SYMBOLS)" || { echo "usage: make icons SYMBOLS=/path/to/SymbolsNerdFont-Regular.ttf"; exit 1; }
	@grep -q "$$(sha256sum "$(SYMBOLS)" | cut -d' ' -f1)" $(FONTS)/README.md || \
		{ echo "$(SYMBOLS) is not the font that $(FONTS)/README.md names"; exit 1; }
	pyftsubset "$(SYMBOLS)" --unicodes-file=$(FONTS)/symbols.txt --flavor=woff2 --layout-features= \
		--output-file=$(FONTS)/new.woff2
	@name="SymbolsNerdFont-subset-$$(sha256sum $(FONTS)/new.woff2 | cut -c1-8).woff2"; \
		rm -f $(FONTS)/SymbolsNerdFont-subset-*.woff2; mv $(FONTS)/new.woff2 "$(FONTS)/$$name"; \
		sed -i "s/SymbolsNerdFont-subset-[0-9a-f]*\.woff2/$$name/" web/static/css/cblstk.css; echo "$$name"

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
## current, and the tests with the race detector (needs cgo and a C compiler).
## internal/panel can take longer than go test's limit of 10 minutes a package
check: lint
	@before="$$(cat web/templates/*_templ.go | sha256sum)"; \
		go tool templ generate >/dev/null 2>&1 || { go tool templ generate; exit 1; }; \
		if [ "$$before" != "$$(cat web/templates/*_templ.go | sha256sum)" ]; then \
			echo "generated templ code was stale and is now regenerated: review and commit it"; exit 1; fi
	go test -race -timeout 30m ./...

## metrics: crapper, dryer and mutator on the Go files the branch changed since
## METRICS_BASE (origin/main), once before the branch is sent (see AGENTS.md
## for the thresholds); a missing tool is skipped
metrics:
	@files="$(METRIC_FILES)"; \
	if [ -z "$$files" ]; then echo "no Go source changed since $(METRICS_BASE): nothing to measure"; exit 0; fi; \
	echo "files since $(METRICS_BASE):"; printf '  %s\n' $$files; \
	for tool in crapper dryer mutator; do \
		if command -v $$tool >/dev/null; then \
			echo "== $$tool"; $$tool $$files || exit 1; \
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

## dev-systemd: build cblstk into ./dev-data/bin and install the server unit
## under your user manager, in $XDG_RUNTIME_DIR (cleared at logout); then run:
## go run ./cmd/cblstk all -runner systemd-user
USER_UNITS = $(XDG_RUNTIME_DIR)/systemd/user
dev-systemd:
	@test -n "$(XDG_RUNTIME_DIR)" || { echo "no XDG_RUNTIME_DIR: is there a user manager?"; exit 1; }
	mkdir -p -m 700 dev-data
	mkdir -p dev-data/bin $(USER_UNITS)
	go build -o dev-data/bin/cblstk $(PKG)
	dev-data/bin/cblstk units -mode user -binary $(CURDIR)/dev-data/bin/cblstk \
		-data $(CURDIR)/dev-data -out $(USER_UNITS)
	systemctl --user daemon-reload

## clean: remove build output
clean:
	rm -rf $(DIST)
