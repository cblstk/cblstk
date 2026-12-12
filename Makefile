# cblstk build tasks. Plain make, no other tools needed except golangci-lint for `lint`.

BINARY := cblstk
DIST   := dist
PKG    := ./cmd/cblstk
ARCHES := amd64 arm64

# Static, reproducible-ish binaries. The version is read from the embedded
# build info (git tag or pseudo-version), so no -X flags are needed.
BUILD := CGO_ENABLED=0 go build -trimpath -ldflags "-s -w"

.PHONY: generate build build-all test lint clean dev-demo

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
	@command -v golangci-lint >/dev/null || \
		{ echo "golangci-lint not installed: https://golangci-lint.run/welcome/install/"; exit 1; }
	golangci-lint run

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
