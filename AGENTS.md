# cblstk - instructions for coding agents

This file is for AI coding agents, local or hosted, and for the people who drive them. It is
the full set of project rules, written so that any agent can follow them with a shell and the
tools named here. People writing code by hand follow the same rules; the README's
"Contributing" section is the short version.

If your agent does not read `AGENTS.md` on its own, point it at this file (for example
`aider --read AGENTS.md`). Claude Code reads it through `CLAUDE.md`, which adds the
Claude-only parts.

## The project
Open-source, self-hosted Minecraft server hosting panel (exaroton-like). AGPL-3.0.
Canonical repo on Forgejo (https://git.h0stb3rry.org/cblstk/cblstk), mirrored read-only to
GitHub (https://github.com/cblstk/cblstk), where CI runs.

### Stack
- Go (latest stable, as set in `go.mod`), single static binary; CGO disabled
- UI: templ + htmx + Alpine.js, xterm.js for the console; assets embedded with go:embed
- Storage: SQLite (modernc.org/sqlite, pure Go), migrations in internal/db/migrations
- Auth: local accounts (argon2id + optional TOTP), optional OIDC (Forgejo)
- Targets: linux/arm64 (Raspberry Pi 5, 16K pages) and linux/amd64

### Architecture
- panel: UI, users, roles, quotas, accounting
- node: runs servers via a Runner interface; talks to panel over an authenticated API
- v1 runs panel + node in one binary (`cblstk all`), but keep the boundary clean:
	the panel never touches processes or files directly, only through the node API
- Runners: process (plain child, used in dev and Docker), systemd (systemd-run with
	MemoryMax and a dedicated user per server). Future: sandboxed/container runner

### Layout
- cmd/cblstk: entrypoint and subcommands (`all`, `server`, `user`, `version`, and
	`run-server`, which only a server's systemd unit runs)
- internal/auth: passwords, TOTP, session tokens, the login limiter (pure functions)
- internal/db: SQLite and its migrations
- internal/panel: the control plane; the only place permissions are decided
- internal/nodeapi: the panel-node contract (API, server states and their transitions)
- internal/node, internal/runner: running servers on one machine
- internal/console: a server's recent console output and its live readers, used by the node
	and by the supervisor inside a systemd unit
- internal/web: HTTP handlers, middleware, the console WebSocket
- web/templates (*.templ, and the generated *_templ.go, which are committed), web/static
- docs/design.md: the design; docs/plans/Mx.md: one plan per milestone; docs/brand: the brand

### Glossary
- **panel**: the control plane, users and permissions; **node**: a machine that runs servers
- **server**: one Minecraft server; its **state** is stopped, starting, running, stopping or
	crashed, and only the transitions in internal/nodeapi are legal
- **runner**: how a node starts a server process; **instance**: one running process
- **role**: viewer, operator or owner, per user and server; **admin**: may do everything
- **actor**: who asks for an action (a logged-in user, or the CLI); every panel method takes one

Read docs/design.md and the plan of the milestone you are working on before you change code.
They are short, and they hold the decisions this file does not repeat.

## Safety rules
- Never touch Minecraft servers, scripts or systemd units that cblstk did not create
- Never run anything as root; never edit system files without asking
- Dev uses ./dev-data and the process runner only
- Never push, open a pull request or post anywhere without your human's go-ahead
- Never commit secrets, a real database or anything from ./dev-data

## Ask your human first
Stop and ask before you:
- add, upgrade or remove a dependency (Go module or vendored browser file); prefer the
	standard library
- change the data model (a new migration) or the node API (internal/nodeapi)
- start a new milestone: write the plan to docs/plans/Mx.md and wait for its review
- send a change to anything in the "Security-sensitive changes" list below without the
	review it needs

## How to work
Every change is made to work, then committed. The slower checks (metrics and the security
review) run once, for the whole branch, before it is sent: see "Sending a change" below.

### Make it work
- Get the data shape right before the logic: types that make illegal states impossible,
	outside input parsed once where it enters (see web.ParsePublicURL, panel.ParseRole)
- Write the failing test first, run it, and check that it fails for the reason you expect.
	Then make the smallest change that makes it pass
- Tests are table-driven and test behavior: call the code as its user does and check what
	that user would see. A test that would still pass if the function returned nothing is no test
- runner and auth code needs tests before any feature uses it
- One decision lives in one place. Take complexity out before you add any
- Errors: wrap with `%w`; no panics outside main
- Every permission check is server-side, in internal/panel; hiding a UI element is never a check

### Make it right (once, before sending)
- Run `make metrics` when the branch's work is done, not after every commit. It runs
	crapper, dryer and mutator on every Go file under cmd/ and internal/ that the branch added
	or changed since `origin/main`, committed or not (`make metrics METRICS_BASE=<ref>` for
	another base). Meet these:
	- **crapper:** every hand-written function under CRAP 10. Split it, test it, or both
	- **dryer:** no duplication at rank 0.8 or above
	- **mutator:** every mutant in changed code killed, and every reachable site covered;
		delete dead code instead of testing it
	- the tools are https://github.com/unclebob/crapper, /dryer and /mutator. If they are
		missing, `make metrics` skips them; say so in the pull request or your report
		instead of guessing
	- `make metrics` leaves out tests and the generated web/templates/*_templ.go
- Fix what it finds in new commits on top; don't rewrite the commits before them
- When you refactor: pin the behavior with tests, change the structure, prove nothing changed

### Before every commit
- `make check` must pass: gofmt, templ fmt, go vet, golangci-lint v2.15, generated templ code
	current, and `go test -race ./...` (the race detector needs cgo and a C compiler). This is
	exactly what CI runs. If golangci-lint is not on the PATH:
	`make check GOLANGCI_LINT=/path/to/golangci-lint`
- After editing a .templ file: `make generate`, and commit the .templ and *_templ.go together
- For a visible change, run the app (`make dev-demo`, then `go run ./cmd/cblstk all`) and
	look at it, or check it with curl
- Metrics and the security review are not per commit: they come once, before sending

### Code style
- Indent with tabs; gofmt and go vet must pass
- Write "-" instead of en/em dashes in docs and comments
- UI work follows docs/brand/brand.md (colors, fonts, logo): use its CSS variables and
	never hardcode hex values in templates
- Templates only read fields of a view model that Go built: compute in Go, render in templ.
	Use `{ }` for every value, never templ.Raw for anything a user supplied

## Security-sensitive changes
A change to authentication, sessions, permission checks, process spawning or config
defaults needs a security review before the branch is sent. One review covers the branch's
whole diff (`git diff origin/main...HEAD`), not each commit. If your agent has a security
review command, run it on that diff; otherwise go through this list and write the result in
the pull request (or, for a milestone, in the report to your human):
- Who can reach the code? Every route behind `guard`, and every one but login and static files
	behind a session
- Is every permission decided in internal/panel, with 404 for a server the user has no role on
	and 403 for a role too weak?
- Is every outside value (path, form, header, flag) parsed and bounded where it enters, and
	every SQL value a bound parameter?
- Does any failure leak detail (paths, causes) to a user who is not an admin? Causes go to the log
- Does a default fail closed? A missing setting must never widen access
- Can a request from another origin, or with a forged Host or X-Forwarded-For, change anything?
- Is anything secret (password, token, TOTP secret) logged, stored in plain text or reused?

Dependencies: after the human agrees to one, check it with `govulncheck ./...`, look at its
upstream (maintained? who publishes it? install scripts?), and pin vendored browser files to
the registry's integrity hash, as web/static/vendor does.

## Commits
- Small commits, one feature or fix each, in an order where every commit builds and passes
- Conventional commit messages: `feat(web): ...`, `fix(panel): ...`, `docs: ...`, `build: ...`
- The body says why, what changed, and how you proved it (the tests, `make check`, what you
	ran by hand). Metrics and the review belong to the branch: the pull request reports them
- **AI assistance is disclosed** with a trailer naming the tool and model, for example
	`Assisted-by: Aider (qwen3-coder 30B, local)` or `Co-Authored-By: Claude <noreply@anthropic.com>`.
	The person who sends the change has read it, run it and answers for it

## Sending a change
Before sending (a pull request, or the push that ends a milestone), work through this list
in order, on the whole branch:
1. `make check` passes on the last commit
2. `make metrics`, and its findings fixed (see "Make it right")
3. if the branch touches anything in "Security-sensitive changes": the security review of the
	branch's diff, and its findings fixed
4. `shellcheck` on every changed `*.sh`, if it is installed
5. the pull request or report names each check and its result, and every tool that was skipped

Fixes go in their own commits on top. Nothing is sent until every check passes.

- Open a pull request on Forgejo, https://git.h0stb3rry.org/cblstk/cblstk (registration is
	open). GitHub is a read-only mirror: a pull request there cannot be merged, because the
	mirror overwrites it
- Forgejo runs no CI, so `make check` passing on your machine is the gate; CI runs on GitHub
	once the change lands
- Report bugs and ideas as Forgejo issues

## Tips for local models
- Work on one small unit at a time: one test, one function, one commit. Run `make check`
	after each step instead of reasoning about whether it would pass; leave `make metrics` and
	the security review for the end, before sending
- Read only the package you change, its tests, docs/design.md and the current plan; the rest
	of the tree is rarely needed
- Never edit *_templ.go by hand, and never "fix" a test by weakening what it checks
- When a check fails twice for the same reason, stop and say what the reason is before trying
	a third fix
