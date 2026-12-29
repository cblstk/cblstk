# Changelog

What each release brought, newest first. How to update is in the
[Admin guide](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Admin-guide#updating).

**Updating from a version older than v0.5.3?** Read the "Before updating" notes of every release after yours.

## v0.9 - alerts and off-site backups

Plan: [M9](docs/plans/M9.md)

- **v0.9.2** (2026-12-29): off-site backups to a machine with SFTP and to Nextcloud. It has all of v0.9.1, which
	was never released on its own: encrypted off-site backups to S3 storage
- **v0.9.0** (2026-12-27): alerts by Telegram, ntfy, JSON to any address and browser notification

## v0.8 - logging in

Plan: [M8](docs/plans/M8.md)

- **v0.8.1** (2026-12-26): logging in with Forgejo, Codeberg or Nextcloud
- **v0.8.0** (2026-12-26): recovery codes for two-factor login, and passkeys. If you turned two-factor login on
	before, make recovery codes on the Account page

## v0.7 - mods, plugins and modpacks

Plans: [M7](docs/plans/M7.md), [v0.7.3](docs/plans/v0.7.3.md), [v0.7.4](docs/plans/v0.7.4.md)

- **v0.7.4** (2026-12-25): switching mods off without removing them, updating everything at once, and updating a
	server's modpack
- **v0.7.3** (2026-12-25): sorting Modrinth's search, and a notice for admins when a new cblstk is out
- **v0.7.2** (2026-12-25): servers made from a modpack on Modrinth
- **v0.7.1** (2026-12-24): a page for each mod, plugin and pack, with its description, gallery and changelogs. Built
	with Go 1.27.5, which has four security fixes
- **v0.7.0** (2026-12-24): mods, plugins, data packs and a resource pack from Modrinth, and a warning before an
	unstable version is installed

## v0.6 - server files

Plan: [M6](docs/plans/M6.md)

- **v0.6.0** (2026-12-23): a file manager, a `server.properties` form and clean-up after upgrades

## v0.5 - creating servers

Plan: [M5](docs/plans/M5.md)

- **v0.5.3** (2026-12-23): **security fix.** On a system install of v0.3.0 to v0.5.2, someone who had already taken
	over the `cblstk` process could, depending on the systemd version, become root. Servers and mods could not do it
	directly. Update if you installed cblstk with install.sh
- **v0.5.2** (2026-12-22): servers can be deleted on a system install
- **v0.5.1** (2026-12-22): a first part of that fix, which was not enough
- **v0.5.0** (2026-12-22): create, edit, upgrade and delete servers, in the panel and from the command line

**Before updating to v0.5.3 or later:** get the new `install.sh` and `update.sh` first, and don't swap the binary by
hand.

- v0.5.2 added a polkit rule and a D-Bus policy: without them cblstk cannot delete servers
- v0.5.3 added `cblstk-limit@.service`: without it cblstk does not start, and `journalctl -u cblstk` says so. Running
	the new update.sh puts it right, and servers keep running meanwhile

Servers added before keep working as they are.

## v0.4 - backups and sleep

Plan: [M4](docs/plans/M4.md)

- **v0.4.2** (2026-12-21): the backup buttons follow a Start or Stop without a reload
- **v0.4.1** (2026-12-21): live backups work on Fabric 26.4, the page says how a backup or restore ended, and the
	console of a stopped server is calm
- **v0.4.0** (2026-12-18): backups, server stats, and servers that sleep when empty and wake on join

**Before updating from v0.3:** cblstk now starts each server with `--port`, the port that `cblstk server list` shows,
and that wins over `server-port` in `server.properties`. Check that each server's two ports match: one that differs
moves to the panel's port at its next start. Update with update.sh, which also installs `cblstk-files@.service`:
backups need it.

## v0.3 - systemd and the Raspberry Pi

Plan: [M3](docs/plans/M3.md)

- **v0.3.1** (2026-12-14): servers start on a system install
- **v0.3.0** (2026-12-14): the systemd runner, with a memory limit and a user per server; servers that keep running when
	cblstk restarts; the panel on a Unix socket; install.sh and update.sh

## v0.2 - accounts

Plan: [M2](docs/plans/M2.md)

- **v0.2.0** (2026-12-13): accounts, two-factor login, sessions, per-server roles, admin pages, and running behind a
	reverse proxy

## v0.1 - the first servers

Plans: [M0](docs/plans/M0.md), [M1](docs/plans/M1.md)

- **v0.1.1** (2026-12-09): the page shows a server's live state
- **v0.1.0** (2026-12-09): start and stop a server, with a live console in the browser
