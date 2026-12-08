# cblstk

Open-source, self-hosted Minecraft server hosting panel (exaroton-like). AGPL-3.0.
Canonical repo on Forgejo, mirrored to GitHub (CI builds there).

## Stack
- Go (latest stable), single static binary; CGO disabled
- UI: templ + htmx + Alpine.js, xterm.js for the console; assets embedded with go:embed
- Storage: SQLite (modernc.org/sqlite, pure Go), migrations in internal/db/migrations
- Auth: local accounts (argon2id + optional TOTP), optional OIDC (Forgejo)
- Targets: linux/arm64 (Raspberry Pi 5, 16K pages) and linux/amd64

## Architecture
- panel: UI, users, roles, quotas, accounting
- node: runs servers via a Runner interface; talks to panel over an authenticated API
- v1 runs panel + node in one binary (`cblstk all`), but keep the boundary clean:
	the panel never touches processes or files directly, only through the node API
- Runners: process (plain child, used in dev and Docker), systemd (systemd-run with
	MemoryMax and a dedicated user per server). Future: sandboxed/container runner

## Layout
- cmd/cblstk: entrypoint and subcommands
- internal/panel, internal/node, internal/runner, internal/auth, internal/db, internal/web
- web/templates (*.templ), web/static
- docs/: design docs and per-milestone plans

## Conventions
- Indent with tabs; gofmt and go vet must pass; use golangci-lint if configured
- No new dependencies without asking first; prefer the standard library
- Errors: wrap with %w, no panics outside main
- Every permission check is server-side; hiding UI elements is never a check
- Tests: table-driven; runner and auth packages need tests before features land
- Small commits, one feature each; conventional commit messages
- Write "-" instead of en/em dashes in docs and comments
- UI work: follow docs/brand/brand.md (colors, fonts, logo) - use CSS variables, never hardcode hex values in templates

## Safety
- Never touch /home/pi/fabric_server, mc-server.sh or the mc-fabric* systemd units
- Never run anything as root; never edit system files without asking
- Dev uses ./dev-data and the process runner only

## Workflow
- Start every milestone in plan mode; write the plan to docs/plans/Mx.md and wait for review
- Ask before changing the data model or the node API
