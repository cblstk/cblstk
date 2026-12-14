# Design - M0 to M3

## Goals
- M0: repo, license, CI (arm64 + amd64 binaries), skeleton, this doc
- M1: start/stop a server and a live console in the browser (no auth yet, dev only,
	bound to 127.0.0.1)
- M2: local accounts, sessions, per-server roles, admin pages, and running behind a
	TLS reverse proxy
- M3: the systemd runner (a memory limit and a dedicated user per server, servers that
	outlive cblstk) and installing on a Raspberry Pi; details in docs/plans/M3.md

## Data model (SQLite)
- users(id, username, password_hash, totp_secret, totp_last_step, oidc_sub, is_admin,
	disabled, created_at)  -- users are disabled, never deleted
- sessions(token_hash, user_id, created_at, last_seen_at, expires_at)  -- SHA-256 of the token
- servers(id, name, node_id, dir, jar, java_path, java_args, port, mem_limit_mb,
	state, created_at)
- server_roles(user_id, server_id, role)  -- owner | operator | viewer
- nodes(id, name, api_url, token_hash)    -- one row "local" in v1
- usage(server_id, started_at, stopped_at, mem_limit_mb)  -- for quotas/billing later
- audit_log(id, user_id, server_id, action, detail, at)

## Auth (M2, details in docs/plans/M2.md)
- Passwords: argon2id (t=3, m=64 MiB, p=4) in PHC strings; 12 to 256 characters.
	Optional TOTP (RFC 6238, SHA-1, 6 digits, 30 s, +-1 step, no code used twice)
- No default account and no setup wizard: the first admin comes from
	`cblstk user add -admin`, which prints a generated password once
- Sessions: random 32-byte token in an HttpOnly, SameSite=Lax cookie (Secure behind
	`-public-url`); 7 days idle, 30 days at most; a new token on every login
- Logins are rate-limited per username (lockout doubling from 1 to 15 minutes) and per
	client IP; every failure looks the same
- Permissions are decided in the panel only: every Service method the web calls takes the
	acting user. No role on a server means 404; too weak a role means 403

| Action | viewer | operator | owner | admin |
|---|---|---|---|---|
| see the server, its state and console output | yes | yes | yes | yes |
| start, stop, send console commands | | yes | yes | yes |
| grant and revoke viewer and operator on the server | | | yes | yes |
| grant and revoke owner | | | | yes |
| manage users | | | | yes |

- Exposure: loopback only by default. With `-public-url https://...` cblstk listens on any
	address and a reverse proxy terminates TLS; the public host joins the Host allowlist.
	The proxy must pass the Host header on. For the login limiter, a request from loopback
	(the proxy) counts against the right-most `X-Forwarded-For` entry, which the proxy adds.
	Known limit: any process on the machine also connects from loopback, so it can choose
	the address it is counted against and get past the per-address limit (the per-username
	lockout still holds). A flag naming the proxy's address would not help, since a local
	proxy is 127.0.0.1 too. M3 fixes it with `-addr unix:<path>`: a socket (0660, group from
	`-socket-group`) that only the proxy can open and server units can't reach
	(`InaccessiblePaths=`); a request on it counts against `X-Forwarded-For`. Over TCP
	the limit stays

## Runner interface (internal/runner)
	type Runner interface {
		Start(ctx context.Context, s ServerSpec) (Instance, error)
	}

	type Instance interface {
		SendCommand(cmd string) error
		Output() <-chan []byte        // raw console bytes
		Stop(ctx context.Context) error // "stop" on stdin, then SIGTERM, then SIGKILL after timeout
		Wait() (exitCode int, err error)
		Stats() (Stats, error)        // RSS from /proc or cgroup memory.current
	}

- ServerSpec: server ID, dir, java path, args, mem limit (the java heap)
- Console output is kept in a ring buffer (e.g. last 1000 lines) so a new
	viewer gets recent history, then live lines
- Stop timeout default 90 s (matches current TimeoutStopSec)

## systemd runner (M3, details in docs/plans/M3.md)
- One template unit, `cblstk-server@<id>.service`, installed once by the admin. The `cblstk`
	user may only start, stop, reset-failed and set-property units matching
	`cblstk-server@<digits>.service` (a polkit rule). Not `systemd-run`: polkit can't limit a
	transient unit by name, so that right would be root
- Each server runs as `cblstk-s<id>` (`DynamicUser=`), in its own `StateDirectory`
	(`/var/lib/cblstk-servers/<id>`), with systemd hardening. `MemoryMax` is the heap plus
	max(512 MiB, heap / 4), and `MemorySwapMax=0`; an out-of-memory kill is a crash
- Inside the unit, `cblstk run-server` supervises java with the process runner's code: it
	keeps the console ring buffer and serves it on `/run/cblstk-servers/<id>/console.sock`,
	to the `cblstk` user only (`SO_PEERCRED`). `systemctl stop` sends it SIGTERM, which runs
	the usual stop: "stop", then SIGTERM, then SIGKILL
- `servers.dir` is a template in this mode: copied into the empty world directory on the
	first start, the jar again when it changes. The template and the spec stay private to
	`cblstk` (the data directory is 0700): the node hands them to the starting unit over
	`/run/cblstk-servers/<id>/provision.sock`, served by the unit's supervisor before java
	runs. Each side checks the other with `SO_PEERCRED` (the node's UID; the unit's MainPID),
	so a server can read its own world and nothing of another server's. Nothing root runs
	reads a path the `cblstk` user can write
- Servers outlive cblstk: on start the node lists the running units, reconnects to their
	consoles and gets the history back; the panel's reconcile keeps their state and usage rows

## Server lifecycle
- States: stopped -> starting -> running -> stopping -> stopped; crashed on bad exit
- "running" when log line matches `Done (...)! For help`
- In the UI each state shows its name as text, coloured from brand.md:
	running = foam, starting and stopping = gold, crashed = love, stopped = muted.
	"waking" and "sleeping" are reserved for wake-on-join (M4)
- Each start/stop writes a usage row

## Console transport
- WebSocket at /servers/{id}/console
- Server -> client: raw bytes for xterm.js; client -> server: one command per message
- Commands are written to stdin with a trailing newline; multiple viewers share one Instance

## Node API (v1: in-process, but defined as an interface)
- ListServers, StartServer, StopServer, SendCommand, StreamConsole, Stats
- Later: same interface over HTTPS + token for remote nodes

## Later milestones (not now)
- M4 backups/stats/wake-on-join
- M5 the server's whole lifecycle in the panel: create (the jar downloaded for the chosen
	version and loader), edit and delete; Modrinth, OIDC, Docker image. Deleting needs the node
	to remove the server's files (a node API change) and ids that are never reused (a
	migration), so a new server can never inherit a deleted one's world
