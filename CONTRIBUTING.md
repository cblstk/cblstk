# Contributing

Contributions are welcome, written by hand or with an AI agent. The rules are the same for both.

- [Where, and what to ask first](#where-and-what-to-ask-first)
- [Build](#build)
- [Try it without Java](#try-it-without-java)
- [Rules for every change](#rules-for-every-change)
- [Where the docs are](#where-the-docs-are)
- [Releases](#releases)

## Where, and what to ask first

- **Pull requests, bugs and ideas** go to Forgejo: https://git.h0stb3rry.org/cblstk/cblstk (registration is open).
	GitHub is a read-only mirror: a pull request there cannot be merged, because the mirror overwrites it
- **Ask first**, in an issue, before adding a dependency, changing the database schema or the node API, or starting
	work on a milestone that has no plan yet
- **AI agents** read [`AGENTS.md`](AGENTS.md), the full set of rules. Most do so on their own. It is readable by
	people too

## Build

Needs Go (the version in `go.mod`) and make.

| Command | Does |
|---|---|
| `make build` | `dist/cblstk` for this machine |
| `make build-all` | `dist/cblstk-linux-amd64` and `dist/cblstk-linux-arm64` |
| `make test` | `go test ./...` |
| `make lint` | gofmt, go vet, golangci-lint |
| `make check` | everything CI checks: lint, generated code current, `go test -race` |
| `make generate` | the Go code of the `.templ` files |
| `make metrics` | crapper, dryer and mutator on your changes, if installed |

- `make lint` and `make check` need [golangci-lint](https://golangci-lint.run/welcome/install/) v2.15. If it is not on
	the PATH: `make check GOLANGCI_LINT=/path/to/golangci-lint`
- The race detector needs cgo and a C compiler
- Binaries are static (`CGO_ENABLED=0`), and CI builds both on every push

## Try it without Java

`fakemc` is a stand-in Minecraft server used by the tests: it prints a start-up log, the `Done (...)! For help` line,
echoes commands and exits on `stop`. Everything stays in `./dev-data`.

```sh
make dev-demo                 # builds dev-data/bin/fakemc, adds a server named "demo" and an admin
go run ./cmd/cblstk all       # serves the panel on http://127.0.0.1:8080
```

1. Log in as `admin`, with the password that `make dev-demo` printed the first time, and open demo
2. Press Start: the state moves to starting, then running, and the console shows the server's output
3. Type `say hi` to see it echoed. Several tabs can watch the same console
4. Stop returns the server to stopped. Ctrl-C on `cblstk all` stops every running server before it exits

### Make it misbehave

Set these in the environment of `cblstk all`:

| Variable | Effect |
|---|---|
| `FAKEMC_CRASH_AFTER=5s` | exits with code 3: the server shows as crashed |
| `FAKEMC_IGNORE_STOP=1` | ignores `stop`, so Stop escalates to SIGTERM after the stop timeout |
| `FAKEMC_PLAYERS=0` | answers status pings with that many players online |

To watch a server sleep, run `FAKEMC_PLAYERS=0 go run ./cmd/cblstk all`, set "Sleep after" to 1 in demo's Settings,
under Server, and start it. About a minute later it sleeps, and the server list of a Minecraft client pointed at `localhost`
shows "Sleeping - join to wake it up". Joining wakes it.

### Try the systemd runner

This runs the servers as units of your own user manager (`systemctl --user`) instead of as children of cblstk:

```sh
make dev-demo dev-systemd     # dev-systemd installs the server unit in $XDG_RUNTIME_DIR, cleared at logout
go run ./cmd/cblstk all -runner systemd-user
```

Start demo, then stop cblstk with Ctrl-C: demo keeps running (`systemctl --user status cblstk-server@1`). Run cblstk
again and the console shows demo's history, still running. Stop it from the panel, or with
`systemctl --user stop 'cblstk-server@*'`.

## Rules for every change

1. **Tests first.** Write a failing, table-driven test that checks behavior, see it fail, then make it pass. Code in
	`internal/auth` and `internal/runner` needs tests before a feature uses it
2. **`make check` passes.** Forgejo runs no CI, so this is the gate. After editing a `.templ` file, run `make generate`
	and commit the generated `*_templ.go` with it
3. **Simple code.** Every hand-written function scores under 10 on the CRAP metric (complexity against test coverage),
	with no copy-pasted code and no untested branches. `make metrics` checks this with
	[crapper](https://github.com/unclebob/crapper), [dryer](https://github.com/unclebob/dryer) and
	[mutator](https://github.com/unclebob/mutator). Run it once, on the whole branch, before you open the pull request
4. **Project conventions.**
	- Standard library first; errors wrapped with `%w`; no panics outside `main`
	- Every permission check in `internal/panel`: hiding a button is never a check
	- The panel reaches servers only through the node API
	- UI colors and fonts from [`docs/brand/brand.md`](docs/brand/brand.md), through its CSS variables
	- "-" instead of en or em dashes
5. **Security-sensitive changes** (login, sessions, permissions, starting processes, config defaults) come with one
	short review of the whole branch in the pull request. [`AGENTS.md`](AGENTS.md) has the checklist, and the full list
	of checks to run before sending
6. **Small commits** with conventional messages (`feat(web): ...`, `fix(panel): ...`). Each says why, what changed and
	how you tested it
7. **AI assistance is disclosed** in a trailer that names the tool and model, such as
	`Assisted-by: Aider (qwen3-coder 30B, local)`. Whoever sends the change has read it, run it and answers for it

## Where the docs are

| What | Where |
|---|---|
| Using and running cblstk | the [wiki](https://git.h0stb3rry.org/cblstk/cblstk/wiki). If your change makes a page wrong, say so in the pull request |
| What each release brought | [`CHANGELOG.md`](CHANGELOG.md) |
| The design all milestones share | [`docs/design.md`](docs/design.md) |
| One plan per milestone, written before its code | [`docs/plans/`](docs/plans) |
| Colors, fonts, logo | [`docs/brand/brand.md`](docs/brand/brand.md) |

## Releases

Pushing a `v*` tag builds both binaries in CI on GitHub and publishes a GitHub Release with them and `SHA256SUMS`. The
version in the README's [Quick install](README.md#quick-install) and the [changelog](CHANGELOG.md) change with each
release.
