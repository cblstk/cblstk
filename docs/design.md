# Design - M0/M1

## Goals
- M0: repo, license, CI (arm64 + amd64 binaries), skeleton, this doc
- M1: start/stop a server and a live console in the browser (no auth yet, dev only,
	bound to 127.0.0.1)

## Data model (SQLite)
- users(id, username, password_hash, totp_secret, oidc_sub, created_at)
- servers(id, name, node_id, dir, jar, java_path, java_args, port, mem_limit_mb,
	state, created_at)
- server_roles(user_id, server_id, role)  -- owner | operator | viewer
- nodes(id, name, api_url, token_hash)    -- one row "local" in v1
- usage(server_id, started_at, stopped_at, mem_limit_mb)  -- for quotas/billing later
- audit_log(id, user_id, server_id, action, at)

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

- ServerSpec: dir, java path, args, mem limit, user (systemd runner only)
- Console output is kept in a ring buffer (e.g. last 1000 lines) so a new
	viewer gets recent history, then live lines
- Stop timeout default 90 s (matches current TimeoutStopSec)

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
- M2 auth + roles, M3 systemd runner on the Pi, M4 backups/stats/wake-on-join,
	M5 server creation, Modrinth, OIDC, Docker image
