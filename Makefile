# cblstk build tasks. Plain make, no other tools needed except golangci-lint for `lint`.

BINARY := cblstk
DIST   := dist
PKG    := ./cmd/cblstk
ARCHES := amd64 arm64

# Static, reproducible-ish binaries. The version is read from the embedded
# build info (git tag or pseudo-version), so no -X flags are needed.
BUILD := CGO_ENABLED=0 go build -trimpath -ldflags "-s -w"

.PHONY: build build-all test lint clean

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

## lint: gofmt check, go vet, golangci-lint
lint:
	@unformatted="$$(gofmt -l .)"; \
		if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi
	go vet ./...
	@command -v golangci-lint >/dev/null || \
		{ echo "golangci-lint not installed: https://golangci-lint.run/welcome/install/"; exit 1; }
	golangci-lint run

## clean: remove build output
clean:
	rm -rf $(DIST)
