<picture>
	<source media="(prefers-color-scheme: dark)" srcset="docs/brand/cblstk-lockup-dark.svg">
	<img alt="cblstk" src="docs/brand/cblstk-lockup-light.svg" width="440">
</picture>

# cblstk

Self-hosted, open-source Minecraft server panel. Servers sleep when empty and wake on join. Single Go binary.

> Status: early development (milestone M0). Nothing runs a server yet.

## Targets

- linux/amd64
- linux/arm64 (including Raspberry Pi 5 with 16K pages)

Binaries are static (`CGO_ENABLED=0`) and CI builds both on every push.

## Build

Needs Go (the version in `go.mod`) and make.

```sh
make build        # dist/cblstk for this machine
make build-all    # dist/cblstk-linux-amd64 and dist/cblstk-linux-arm64
make test         # go test ./...
make lint         # gofmt, go vet, golangci-lint
./dist/cblstk version
```

`make lint` needs [golangci-lint](https://golangci-lint.run/welcome/install/) v2.

## License

AGPL-3.0, see [LICENSE](LICENSE).
