<picture>
	<source media="(prefers-color-scheme: dark)" srcset="docs/brand/cblstk-lockup-dark.svg">
	<img alt="cblstk" src="docs/brand/cblstk-lockup-light.svg" width="440">
</picture>

# cblstk

Self-hosted, open-source Minecraft server panel. Servers sleep when empty and wake on join. Single Go binary.

> Status: early development, at M2 (v0.2.0): the panel starts and stops servers
> and shows a live console in the browser, with local accounts, two-factor login and per-server
> roles. It listens on loopback only, unless it runs behind a TLS reverse proxy. Sleeping and
> waking on join come in M4; see the [roadmap](#roadmap).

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
make check        # everything CI checks: lint, generated code current, go test -race
make metrics      # crapper, dryer and mutator on your changes, if installed
./dist/cblstk version
```

`make lint` and `make check` need [golangci-lint](https://golangci-lint.run/welcome/install/)
v2.15 (if it is not on the PATH: `make check GOLANGCI_LINT=/path/to/golangci-lint`), and the race
detector needs cgo and a C compiler.

## Try it without Java

`fakemc` is a stand-in Minecraft server used by the tests: it prints a start-up log, the
`Done (...)! For help` line, echoes commands and exits on `stop`. Everything stays in `./dev-data`.

```sh
make dev-demo                 # builds dev-data/bin/fakemc, adds a server named "demo" and an admin
go run ./cmd/cblstk all       # serves the panel on http://127.0.0.1:8080
```

`make dev-demo` prints the `admin` user's password the first time. Log in with it, then open
demo. Start moves the state to starting, then running, and the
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

## Users and roles

There is no default account and no set-up page. The first admin comes from the command line,
which needs the data directory, as every `cblstk user` command does:

```sh
go run ./cmd/cblstk user add -name alice -admin     # prints a generated password, once
```

Passwords are generated (26 random characters) and shown once; change yours on the Account page, where
you can also turn on two-factor login with an authenticator app. The same commands are the way
back in when an admin is locked out:

| Command | Does |
|---|---|
| `user add -name N [-admin]` | add a user, with a generated password |
| `user list` | list users |
| `user passwd -name N` | give a user a new generated password and end their sessions |
| `user reset-totp -name N` | turn off a user's two-factor login |
| `user disable -name N`, `user enable -name N` | disable a user (ending their sessions), or enable them |
| `user grant -name N -server S -role R`, `user revoke -name N -server S` | give or take a role on a server |

Each user sees only the servers they have a role on:

- **viewer**: the server, its state and its console output
- **operator**: also start, stop and console commands
- **owner**: also grant and revoke viewer and operator, in the server page's Access section

Admins see and do everything on every server, grant and revoke owner, and manage users on the
Users page. Users are disabled, never deleted, so the audit log keeps who did what.

## Behind a reverse proxy

The panel serves plain HTTP, so on its own it listens on loopback only. To reach it from other
machines, put a TLS reverse proxy on the same machine in front of it and tell cblstk its public
URL:

```sh
cblstk all -addr 127.0.0.1:8080 -public-url https://panel.example
```

With `-public-url`, the panel accepts the public host in `Host`, marks the session cookie
Secure, and counts login attempts against the client address the proxy adds as the last
`X-Forwarded-For` entry (only for requests from loopback, where the proxy is). `-addr` may then
be any address, but keep it on loopback so that the proxy is the only way in.

The proxy must pass `Host` on unchanged, set `X-Forwarded-For`, and forward WebSocket upgrades
(the console). [Caddy](https://caddyserver.com/) does all three by default and gets the
certificate itself:

```caddyfile
panel.example {
	reverse_proxy 127.0.0.1:8080
}
```

nginx needs each one spelled out:

```nginx
map $http_upgrade $connection_upgrade {
	default upgrade;
	''      close;
}

server {
	listen 443 ssl;
	server_name panel.example;
	ssl_certificate     /etc/letsencrypt/live/panel.example/fullchain.pem;
	ssl_certificate_key /etc/letsencrypt/live/panel.example/privkey.pem;

	location / {
		proxy_pass http://127.0.0.1:8080;
		proxy_set_header Host $host;
		proxy_set_header X-Forwarded-For $remote_addr;   # replaces whatever the client sent
		proxy_http_version 1.1;
		proxy_set_header Upgrade $http_upgrade;
		proxy_set_header Connection $connection_upgrade;
		proxy_read_timeout 1h;   # a quiet console; it reconnects after a timeout anyway
	}
}
```

Without `proxy_set_header Host $host` the console's WebSocket is refused, and so is every form
from a browser that does not send Fetch Metadata. Without the `X-Forwarded-For` line, nginx
passes on whatever the client sent there, so a client could choose the address its login attempts
count against.

## Releases

Pushing a `v*` tag builds both binaries in CI and publishes a GitHub Release with them and
`SHA256SUMS`. To check a download:

```sh
sha256sum -c --ignore-missing SHA256SUMS
```

## Roadmap

Each milestone gets a plan in [`docs/plans/`](docs/plans) before any code is written;
[`docs/design.md`](docs/design.md) holds the design they share.

| Milestone | What it brings | Status |
|---|---|---|
| [M0](docs/plans/M0.md) | Repo, CI building amd64 and arm64, the skeleton | done |
| [M1](docs/plans/M1.md) | Start and stop a server, live console in the browser | done, released as v0.1.0 and v0.1.1 |
| [M2](docs/plans/M2.md) | Accounts, two-factor login, sessions, per-server roles, admin pages, running behind a reverse proxy | done, released as v0.2.0 |
| M3 | The systemd runner (memory limit and a dedicated user per server) and running on a Raspberry Pi | next |
| M4 | Backups, server stats, servers that sleep when empty and wake on join | planned |
| M5 | Creating servers in the panel, Modrinth, OIDC login (Forgejo), a Docker image | planned |

## Contributing

Contributions are welcome, written by hand or with an AI agent. The rules are the same for both.

- **Where:** open a pull request on Forgejo, https://git.h0stb3rry.org/cblstk/cblstk
	(registration is open), and report bugs and ideas as issues there. GitHub is a read-only
	mirror: a pull request there cannot be merged, because the mirror overwrites it
- **AI agents:** [`AGENTS.md`](AGENTS.md) is the full set of rules, written for agents
	(local or hosted) and readable by people. Most agents read it on their own
- **Ask first** (in an issue) before adding a dependency, changing the database schema or the
	node API, or starting work on a milestone that has no plan yet

Requirements for every change:

1. **Tests first.** Write a failing, table-driven test that checks behavior, see it fail, then
	make it pass. Code in `internal/auth` and `internal/runner` needs tests before a feature
	uses it
2. **`make check` passes.** It runs what CI runs: gofmt, templ fmt, go vet, golangci-lint v2.15,
	a check that the generated templ code is current, and `go test -race ./...`. Forgejo runs no
	CI, so this is the gate. After editing a `.templ` file, run `make generate` and commit the
	generated `*_templ.go` with it
3. **Simple code.** Every hand-written function scores under 10 on the CRAP metric (complexity
	against test coverage), with no copy-pasted code and no untested branches. `make metrics`
	checks this with [crapper](https://github.com/unclebob/crapper),
	[dryer](https://github.com/unclebob/dryer) and [mutator](https://github.com/unclebob/mutator)
	if they are installed. Run it once, on the whole branch, before you open the pull request
4. **Project conventions.** Standard library first; errors wrapped with `%w`, no panics
	outside `main`; every permission check in `internal/panel` (hiding a button is never a
	check); the panel reaches servers only through the node API; UI colors and fonts from
	[`docs/brand/brand.md`](docs/brand/brand.md) through its CSS variables; "-" instead of
	en or em dashes
5. **Security-sensitive changes** (login, sessions, permissions, starting processes, config
	defaults) come with one short review of the whole branch in the pull request. AGENTS.md
	has the checklist and the full list of checks to run before sending
6. **Small commits** with conventional messages (`feat(web): ...`, `fix(panel): ...`). Each
	says why, what changed and how you tested it. AI-assisted commits name the tool and model in
	a trailer, such as `Assisted-by: Aider (qwen3-coder 30B, local)`. Whoever sends the change
	has read it, run it and answers for it

## License

AGPL-3.0, see [LICENSE](LICENSE).
