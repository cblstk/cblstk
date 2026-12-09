<picture>
	<source media="(prefers-color-scheme: dark)" srcset="docs/brand/cblstk-lockup-dark.svg">
	<img alt="cblstk" src="docs/brand/cblstk-lockup-light.svg" width="440">
</picture>

# cblstk

Self-hosted, open-source Minecraft server panel. Servers sleep when empty and wake on join. Single Go binary.

> Status: early development (milestone M1). Starts and stops servers and shows a live console
> in the browser. There is no login yet, so the panel only listens on loopback.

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

## Try it without Java

`fakemc` is a stand-in Minecraft server used by the tests: it prints a start-up log, the
`Done (...)! For help` line, echoes commands and exits on `stop`. Everything stays in `./dev-data`.

```sh
make dev-demo                 # builds dev-data/bin/fakemc and adds a server named "demo"
go run ./cmd/cblstk all       # serves the panel on http://127.0.0.1:8080
```

Open the panel and choose demo. Start moves the state to starting, then running, and the
console shows the server's output. Type `say hi` to see it echoed. Several tabs can watch the same
console. Stop returns the server to stopped. Ctrl-C on `cblstk all` stops every running server
before it exits.

Useful fakemc switches, set in the environment of `cblstk all`:
`FAKEMC_CRASH_AFTER=5s` exits with code 3 (the server shows as crashed), `FAKEMC_IGNORE_STOP=1` ignores
`stop` so Stop escalates to SIGTERM after the stop timeout.

## Add a real server

Put the server jar in its own directory under `dev-data/servers/` and register it:

```sh
mkdir -p dev-data/servers/survival            # copy server.jar here and accept eula.txt
go run ./cmd/cblstk server add -name survival -jar server.jar -mem 4096
go run ./cmd/cblstk server list
```

`-java` picks the Java binary (default `java` on the PATH), `-java-args` adds JVM flags and
`-port` records the port set in `server.properties`. The panel runs
`java [args] -Xmx<mem>M -jar <jar> nogui` in the server directory.

## Releases

Pushing a `v*` tag builds both binaries in CI and publishes a GitHub Release with them and
`SHA256SUMS`. To check a download:

```sh
sha256sum -c --ignore-missing SHA256SUMS
```

## License

AGPL-3.0, see [LICENSE](LICENSE).
