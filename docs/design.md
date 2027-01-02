# Design - M0 to M9, and the restyle

## Goals
- M0: repo, license, CI (arm64 + amd64 binaries), skeleton, this doc
- M1: start/stop a server and a live console in the browser (no auth yet, dev only,
	bound to 127.0.0.1)
- M2: local accounts, sessions, per-server roles, admin pages, and running behind a
	TLS reverse proxy
- M3: the systemd runner (a memory limit and a dedicated user per server, servers that
	outlive cblstk) and installing on a Raspberry Pi; details in docs/plans/M3.md
- M4: server stats, backups (by hand or scheduled; download, restore, delete) and servers
	that sleep when empty and wake when a player joins; details in docs/plans/M4.md
- M5: a server's whole lifecycle in the panel and the CLI: create (the jar or installer
	downloaded for the chosen loader and version), edit, upgrade and delete; details in
	docs/plans/M5.md
- M6: a server's files in the panel: a file manager, a `server.properties` form and cleaning up
	after upgrades; details in docs/plans/M6.md
- M7: mods, plugins, data packs and a resource pack from Modrinth (v0.7.0), then a page about
	each project (v0.7.1) and servers created from a modpack (v0.7.2); details in
	docs/plans/M7.md
- v0.7.3: sorting Modrinth's search, and a notice for admins that a new cblstk is out; details in
	docs/plans/v0.7.3.md
- v0.7.4: switching mods off without removing them, updating everything at once, and updating the
	modpack a server was made of; details in docs/plans/v0.7.4.md
- M8: recovery codes and passkeys (v0.8.0), then logging in with Forgejo, Codeberg or Nextcloud
	(v0.8.1); details in docs/plans/M8.md
- M9: alerts by Telegram, ntfy, JSON and browser notification (v0.9.0), then encrypted off-site backups
	to S3 (v0.9.1), SFTP and WebDAV (v0.9.2); details in docs/plans/M9.md
- Restyle (v0.10.0, without a number, so that M10 to M12 keep theirs): the look of https://cblstk.dev, a tree of
	servers, a status line, tabs on a server's page, keys, and an editor for files; details in docs/plans/restyle.md

## Data model (SQLite)
- users(id, username, password_hash, totp_secret, totp_last_step, oidc_sub, is_admin,
	disabled, has_password, created_at)  -- users are disabled, never deleted. has_password is 0
	for an account that a login provider made (M8). oidc_sub was never used
- recovery_codes(user_id, code_hash)  -- SHA-256; a used one is deleted (M8)
- passkeys(id, user_id, name, credential_id, public_key, sign_count, backup_eligible, created_at,
	last_used_at)  -- M8. backup_eligible: it can be synced; a login must say the same
- oidc_providers(id, name, issuer, client_id, client_secret, make_accounts)  -- M8
- oidc_links(user_id, provider_id, sub, name)  -- who a user is at a provider (M8)
- sessions(token_hash, user_id, created_at, last_seen_at, expires_at)  -- SHA-256 of the token
- servers(id, name, node_id, dir, jar, java_path, java_args, port, mem_limit_mb,
	state, sleep_after_min, backup_every_h, backup_keep, loader, game_version, build,
	pending_pack, pack, next_pack, created_at)  -- AUTOINCREMENT ids (M4): an id is never reused, so a new server never
	inherits another's world or backups. loader is '' for a CLI server with its own jar (M5).
	pending_pack is the Modrinth version of the modpack a server is made of until it has run,
	then '' (M7). pack is the version it was made of, which stays, and next_pack the one it is
	being updated to, '' if there is none (v0.7.4).
	Deleting a server deletes its row and every row about it, usage and audit_log included,
	once its usage is copied to deleted_usage
- server_roles(user_id, server_id, role)  -- owner | operator | viewer
- nodes(id, name, api_url, token_hash)    -- one row "local" in v1
- usage(server_id, started_at, stopped_at, mem_limit_mb)  -- for quotas/billing later
- deleted_usage(server_id, server_name, owners, started_at, stopped_at, mem_limit_mb)  -- the
	usage of deleted servers (M5); server_id references nothing, owners are the usernames at
	the deletion
- audit_log(id, user_id, server_id, action, detail, at)
- settings(id, release_check, push_key)  -- one row: what admins set for the whole panel (v0.7.3).
	push_key signs browser notifications (M9)
- alert_targets(id, name, kind, address, secret, chat)  -- where alerts go: Telegram, ntfy, JSON (M9)
- push_browsers(id, user_id, name, endpoint, p256dh, auth, created_at)  -- browsers that get alerts (M9)
- offsite_target(id, kind, address, region, folder, username, secret, host_key, passphrase, install,
	keep)  -- one row or none: where backups are copied to (M9). install is random, and the folder
	there that this cblstk's copies are in
- offsite_copies(server_id, name, size, copied_at, deleted)  -- what was copied, so that a copy deleted on
	purpose isn't sent again (M9). servers.offsite says if a server's backups are copied

## Auth (M2, details in docs/plans/M2.md)
- Passwords: argon2id (t=3, m=64 MiB, p=4) in PHC strings; 12 to 256 characters.
	Optional TOTP (RFC 6238, SHA-1, 6 digits, 30 s, +-1 step, no code used twice)
- No default account and no setup wizard: the first admin comes from
	`cblstk user add -admin`, which prints a generated password once
- Sessions: random 32-byte token in an HttpOnly, SameSite=Lax cookie (Secure behind
	`-public-url`); 7 days idle, 30 days at most; a new token on every login
- Logins are rate-limited per username (lockout doubling from 1 to 15 minutes) and per
	client IP, or /64 network for IPv6; every failure looks the same
- Permissions are decided in the panel only: every Service method the web calls takes the
	acting user. No role on a server means 404; too weak a role means 403

| Action | viewer | operator | owner | admin |
|---|---|---|---|---|
| see the server, its state and console output | yes | yes | yes | yes |
| start, stop, send console commands | | yes | yes | yes |
| grant and revoke viewer and operator on the server | | | yes | yes |
| grant and revoke owner | | | | yes |
| see stats | yes | yes | yes | yes |
| see backups, back up now | | yes | yes | yes |
| download, restore, delete a backup | | | yes | yes |
| change sleep and backup settings | | | yes | yes |
| see, download and change the server's files and properties, clean up | | | yes | yes |
| find, install, update and remove mods, plugins and packs from Modrinth (M7) | | | yes | yes |
| switch those off and on, update the modpack a server was made of (v0.7.4) | | | yes | yes |
| create a server (with an optional owner), from a modpack too (M7) | | | | yes |
| rename, upgrade to a newer version or build, retry an install | | | yes | yes |
| change memory, port, Java path and arguments | | | | yes |
| delete a server | | | | yes |
| manage users | | | | yes |
| add, change and remove login providers (M8) | | | | yes |
| set where alerts go and where backups are copied to; see, restore and delete older copies (M9) | | | | yes |
| restore and delete a server's off-site copies, switch copying off for it (M9) | | | yes | yes |
| see that a new cblstk is out, turn the check for it off and on (v0.7.3) | | | | yes |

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

## Other ways to log in (M8, details in docs/plans/M8.md)
- The username and password always keeps working, so no device or provider that fails locks everyone out
- **Recovery codes:** ten, made with two-factor login, each good once in place of the app's code. The
	password is still needed
- **Passkeys** log in alone, without username or code: user verification is required, so the device has asked
	for a PIN or fingerprint. They are bound to the public URL's host name
- **Providers** (OIDC: Forgejo, Codeberg, Nextcloud) are set up by an admin on a page, several at once.
	A user links an account there with password and code; from then on that login asks for nothing more here.
	Users are known by provider and `sub`, never by name or email. Removing a provider ends the sessions
	of the users who had linked it, but for the one it is removed in
- A provider may make accounts at the first login, if an admin ticks it: never an admin, no role on any
	server, no password. A username that is taken is refused, never merged. Without a password the account
	can't confirm any change to itself, until an admin's password reset gives it one
- Adding, removing and linking need the password and a code. An admin's password reset removes passkeys
	and links too, but not the link of an account without a password
- Challenges and states are single-use, expire, and are kept in memory. These logins count per IP in the
	limiter, never against a username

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
	user may only start, stop, reset-failed and clean (with the ref that
	`systemctl clean` takes first) units matching
	`cblstk-server@<digits>.service` (a polkit rule). Not `systemd-run`: polkit can't limit a
	transient unit by name, so that right would be root
- Each server runs as `cblstk-s<id>` (`DynamicUser=`), in its own `StateDirectory`
	(`/var/lib/cblstk-servers/<id>`), with systemd hardening. `MemoryMax` is the heap plus
	max(512 MiB, heap / 4), and `MemorySwapMax=0`; an out-of-memory kill is a crash
- The limit is set before each start by a unit of its own, `cblstk-limit@<id>-<MB>.service`,
	which the `cblstk` user may start and nothing else. It runs `cblstk set-limit` as root,
	without capabilities or network. The server and the limit come from the unit's name, parsed
	strictly: it reads no file. The `cblstk` user has no `set-property` right itself, because
	polkit sees the unit and the verb but not the property, so that right covers them all
- From systemd 257, whoever may start a unit's name may also create that unit, with any
	command, if no file has it. So install.sh installs the polkit rules only once systemd has
	loaded the units, and the limit unit's grant is a rules file of its own,
	`49-cblstk-limit.rules`: an older install.sh, which knows neither, installs neither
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

## Backups (M4, details in docs/plans/M4.md)
- Files on the node: `<data>/backups/<id>/<UTC time>-<manual|auto>.tar.gz`, a gzip tar of the
	world (directories and regular files only), written to `.part` and renamed when complete;
	capped by `-backup-max-mb` and a 1 GiB free-space floor
- A running server is flushed first through its console: `save-off`, wait for its answer,
	`save-all flush`, wait for `Saved the game`, pack, `save-on`. Only a save logged after the
	answer to `save-off` counts: an earlier one may still be on its way to the node. An answer
	follows the server's log prefix, bare or as `System chat: ` (Fabric 26.4)
- Runners pack and restore worlds (`runner.Worlds`). The process runner does it itself; under
	systemd a second unit per server, `cblstk-files@<id>.service`, runs `cblstk run-files` as the
	server's own dynamic user and serves one pack or restore on `files.sock`, with the same peer
	checks as provision.sock. cblstk never reads a world
- Per server, owners set "back up every N hours" and "keep the last K"; the panel runs the
	schedule and prunes only scheduled backups. A server that has not run since its last backup
	is not backed up again

## Off-site backups (M9, details in docs/plans/M9.md)
- One target for the whole panel, set by an admin: S3, SFTP or WebDAV (Nextcloud). Every finished backup is
	copied, newest first, one at a time, unless an owner switches that off for the server
- Copies are always encrypted, with a passphrase and in the `age` format, so that they can be opened without
	cblstk. The panel reads the backup through the node API, encrypts and sends it: the node knows neither
	the storage's secret nor the passphrase
- A machine with SFTP gets nothing, not even a password, before an admin has confirmed its key's fingerprint, and nothing
	more once it shows another key. cblstk logs in with a key of its own, or a password
- Deleting a backup or a server leaves its copies. Only scheduled copies are pruned, by a number of their own
- A restore stores the whole copy on the node and checks it to its end before the world is touched
- Copies are in a folder with a random name for each install: server ids start over on a new one, which must
	not overwrite the old one's copies. Admins can restore those into any server

## Alerts (M9, details in docs/plans/M9.md)
- What is reported: a crash, a scheduled backup that failed, an off-site copy that failed. One that keeps failing
	is reported once, and once more when it works again
- They go to a Telegram bot, ntfy, any address as JSON, and browsers (web push). Only admins set these:
	cblstk calls the address that was typed in. Never console output, which can hold chat and IP addresses
- Sent in the background, with `https` only (or `http` on loopback), no redirects and few tries. An address can
	be a secret itself, so it is never logged or shown whole
- A browser gets alerts through its maker's push service, encrypted for that browser alone. It belongs to the
	admin who added it: nothing is sent once they are disabled or no longer an admin

## Creating, upgrading and deleting (M5, details in docs/plans/M5.md)
- Loaders: Vanilla, Fabric and Paper are one jar, run with `-jar`. Forge (MC 1.17 on) and
	NeoForge (1.20.2 on) are an installer: the server's own process runs it once on the first
	start after an install or upgrade, inside the server's sandbox, then starts the server
	from its args file (`@libraries/.../unix_args.txt`). It shows as `starting`
- internal/loaders reads each loader's metadata. The panel lists versions and pins a build;
	the node downloads it as a task (`install`): https only, from a fixed list of hosts, at most
	256 MiB, checked against the source's hash where it has one, written to `.part` and renamed.
	It writes `eula.txt` once an admin has accepted the EULA. "Needs Java N" comes from
	Mojang's version JSON; the Java path stays the admin's choice
- A server the panel creates lives in `<data>/servers/<id>`. Ports are unique among
	servers, and no server's directory is, contains or is inside another's.
	An upgrade keeps the loader and must be newer: Minecraft can't load a world a newer version
	saved
- Delete: a stopped, crashed or sleeping server, by an admin who types its name. The node
	removes the world (under systemd `systemctl clean --what=state`, the polkit rule's `clean`
	verb for server units only, and a D-Bus policy, since systemd's own keeps CleanUnit for
	root), the template or dir and the backups; then the panel copies
	its usage to deleted_usage, deletes every row about it and audits the deletion with no
	server id
- The CLI asks the running cblstk on `<data>/control.sock` (0600, the peer's UID must be
	cblstk's), as the CLI actor, through the same panel methods as the web

## Server files (M6, details in docs/plans/M6.md)
- A file request (list, read, write, make a folder, move, remove) goes where a backup does:
	`runner.Files`. The process runner does it itself; under systemd `cblstk-files@<id>.service`
	does, as the server's own user. Every rule about what may be touched is in internal/world,
	through an os.Root; links and special files are never opened
- One request per server at a time, and none during a task. A change keeps the server from
	starting; a read does not. While the server runs, world data and the lists Minecraft
	rewrites can't be changed, and nothing is renamed or removed
- An owner who uploads a jar runs code: in the server's sandbox under systemd, as cblstk's own
	user with the process runner

## Content from Modrinth (M7, details in docs/plans/M7.md)
- **Content** is what Modrinth has for a server: mods (Fabric, Forge, NeoForge), plugins (Paper),
	data packs (every loader) and one resource pack, which players download from Modrinth
- Nothing is stored about it: the files are the truth. The node hashes the files in a content
	folder and the panel asks Modrinth which versions they are, so what was uploaded by hand or
	came back with a backup is recognised too. Modrinth sees the hashes of all of them
- Only the panel talks to Modrinth, never the browser. internal/modrinth reads its API, as
	internal/loaders reads the loaders' metadata. Images (v0.7.1) come through the panel too,
	from `cdn.modrinth.com` only
- A project's description is a stranger's text (v0.7.1): internal/markup reads it into a tree
	that can only hold what is allowed, and the templates escape all of it
- The node downloads, as a task: https from `cdn.modrinth.com` only, every file checked against
	its SHA-512 before anything in the server changes. Adding works while the server runs;
	replacing and removing need it stopped
- A mod is code, as an uploaded jar is: it runs in the server's sandbox
- A new server can be made of a modpack (v0.7.2), by an admin. The panel reads the index in the
	pack's archive by range requests, for the loader's exact build and the files; the node
	downloads those, unpacks the archive's overrides over them and installs the jar last, so a
	server with half a pack can't start. The panel remembers the pack's version until the server
	has run, so that a failed install can be tried again
- A search is sorted as Modrinth does it (v0.7.3): by relevance, downloads, followers, newest or
	recently updated
- A file is switched off by its name (v0.7.4): `.disabled` at the end, as launchers do. An update
	leaves it off

## Updating a modpack (v0.7.4, details in docs/plans/v0.7.4.md)
- An update compares three things: the pack's old version, its new one and what is on the server.
	What the pack didn't change stays. What it did change is replaced, and a file that was also
	changed on the server is kept as `<name>.old`. What the owner added stays, and what the owner
	removed stays away. `server.properties`, the player lists and worlds are never touched, but for
	a world's data packs
- Mods are matched by their project on Modrinth, not by file name, so there are never two of one
- `.cblstk-modpack`, in the server's world, says which version it has. While files are being changed
	it says from which to which, so that a crash among them is known too: the server doesn't start
	until the update is finished. The new version alone is written last. The file goes into backups, so a restored one is known for what it is. The database alone would be wrong then.
	Without that file the version is the one the server was made of: it was never updated
- One task on the node: a backup if asked for, the downloads, the loader's jar, then all files in one
	request to the world. The panel stores the new loader build only once that has succeeded, so a
	backup or a download that fails leaves a server that starts as before
- Never to an older Minecraft version or another loader

## New releases (v0.7.3, details in docs/plans/v0.7.3.md)
- The panel asks GitHub for the latest release at start and once a day, in the background, and
	keeps the answer in memory. Admins see a notice on the start page; a failure is only logged
- It never updates cblstk: that takes root, which it doesn't have. On a system install the notice
	has the commands to run. A version from GitHub ends up in them, so only `v` and three plain
	numbers are accepted, and nothing else in the answer is used
- Only release builds ask. It is on by default, and an admin turns it off and on with a button on
	the start page. Off means nothing is asked and nothing shown

## The panel's pages (restyle, v0.10.0, details in docs/plans/restyle.md)
- Every page is HTML that Go built, and works without JavaScript but for the console, passkeys and alerts in a browser.
	htmx replaces blocks of it, and a few small scripts in web/static add the rest: no framework and no build step
- The tree, the status line and the server list are one view, built once for whole pages from `panel.Servers`, so they name only the
	servers that the user has a role on. One request every 5 s brings all states, and says if cblstk can't be reached
- A server has tabs, each with an address of its own: Overview, Console, Files, Mods (or Plugins, Data packs), Backups and
	Settings. A tab that a user can't use isn't shown, and its address answers as the panel decides: hiding is never the check
- The keys are written on what they press, so a page offers none for what the user may not do. They can be turned off
- What takes something away asks first, in the page and without JavaScript
- An error is a page for a browser, and a line of text for everything else, such as htmx. Its cause goes to the log only
- Times are sent in UTC, and shown in the browser's zone
- The theme, the sizes of the windows and the keys are kept in the browser, not in the database
- Colors, fields and states are in docs/brand/brand.md. A test computes the contrast of every pair of colors

## Stats (M4)
- The node samples every server with a process every 10 s: memory (cgroup memory.current, or
	the RSS of its processes without a memory controller), CPU, and players by a Server List
	Ping to `127.0.0.1:<port>`. It keeps the last hour in memory
- The panel adds hours run this month from the usage table

## Server lifecycle
- States: stopped -> starting -> running -> stopping -> stopped; crashed on bad exit;
	sleeping (M4) for a server stopped because nobody played on it
- "running" when log line matches `Done (...)! For help`
- In the UI each state shows its name as text, coloured from brand.md:
	running = foam, starting and stopping = gold, crashed = love, stopped and sleeping = the color of
	secondary text. A wake is an ordinary start, so there is no "waking" state
- Sleep (M4): an owner sets "sleep after N minutes empty". The node stops a server whose
	player count has been 0 that long (never when the count is unknown), then listens on its
	port: a status ping gets a "sleeping" message, a login attempt starts the server and tells
	the player to join again. Stop on a sleeping server lets the port go. The panel's port is the
	server's real one: the runner passes `--port`
- Each start/stop writes a usage row
- Create (M5): a new server is stopped, with an install task; a start waits for it (busy).
	Delete (M5) only from stopped, crashed or sleeping

## Console transport
- WebSocket at /servers/{id}/console, which is the Console tab for anything that doesn't ask for a WebSocket
- Server -> client: raw bytes for xterm.js; client -> server: one command per message
- Commands are written to stdin with a trailing newline; multiple viewers share one Instance

## Node API (v1: in-process, but defined as an interface)
- ListServers, StartServer, StopServer, SendCommand, StreamConsole, Stats, Watch
- M4: UpdateServer, SleepServer, Backup, Backups, OpenBackup, RestoreBackup, DeleteBackup; a
	server's spec carries its port and sleep setting, and its status the task running
- M5: InstallServer and DeleteServer; a spec carries its args file, and a task can be `install`
	or `delete`
- M6: ListFiles, ReadFile, WriteFile, MakeDir, MoveFile and RemoveFile, each with a parsed
	`FilePath`
- M7: SumFiles and InstallFiles; a task can be `content`. Then InstallPack: InstallServer with a
	modpack, whose files come before the jar
- v0.7.4: UpdatePack, from one version of a modpack to another; a task can be `pack`
- M9: RestoreCopy, a restore from a stream
- Later: same interface over HTTPS + token for remote nodes

## Later milestones (not now)
In this order; each gets a plan before any code:
- Several mods at once (decided 2026-12-29, for v0.10.1): ticking mods, plugins or data packs in the search, which stay
	ticked while searching on, then one list with what they need and what conflicts, then installing all. The plan has
	to say how the page shows real progress, such as "3 of 12 files": the node only says that it is downloading, so
	that needs a change to the node API
- M10 portable Java: creating or upgrading a server downloads the Java its Minecraft version needs
	(Adoptium's builds) into cblstk's own directory, never system-wide. An admin can still set a
	Java path, and a setting turns the downloads off
- Uninstalling (decided 2026-12-29, without a number either): a command of cblstk that removes all that
	install.sh set up (the service and units, the polkit rules, the D-Bus policy, the settings, the program). It
	asks about each kind of data by itself, such as the servers, their backups, and the database with users and
	settings, and keeps what isn't confirmed. It needs root, so an admin runs it in a terminal, never the panel.
	It touches nothing that cblstk didn't make, and leaves off-site copies. Before the database goes it says
	that the passphrase of those copies goes with it
- M11 the Docker image. With M10 it needs no Java inside
- M12 packages, attached to each GitHub release: Arch Linux (also on the AUR) and .deb, for amd64
	and arm64. They set up what install.sh does. No Windows installer: cblstk runs only on Linux

Wanted (2026-12-29), without a place in that order or a date; each gets a plan too:
- The relay: players join a server behind a router without port forwarding, through a machine that anyone can
	host. The idea is worked out in docs/relay-plan.md
- Several off-site storages at once, such as Nextcloud and Cloudflare R2, each set up, tested and disconnected on
	its own, so that one can go and the other stays. M9 has one at a time: setting up another replaces it, which the
	page doesn't say clearly enough. The plan has to say whether every
	backup goes to all of them, and it probably needs a migration, since the database has room for one
- A live demo page: anyone can look around the panel in a browser before installing it, without an account of
	their own. The plan has to say whether it is a real cblstk with stand-in servers, as `make dev-demo` has, or
	a static copy of the pages, what a visitor may change and when that is reset, and where it runs. A visitor
	must never reach a real server, start a process of their choice, or make cblstk call an address they typed

- Optional, if someone wants them: CurseForge (its API needs a key, which an open-source binary
	can't keep secret, and authors can forbid downloads by other apps; its files can be uploaded
	by hand in the file manager), applying a modpack to a server that wasn't made of one, updating
	mods without being asked to, content in the CLI, alerts by email, and an .rpm package (it needs
	testing with SELinux)

Only M11 builds on an earlier one, M10; any other can move up. Plans written before 2026-12-26 use the
old numbers: M9 for the Docker image, M10 for off-site backups and alerts
