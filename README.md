<picture>
	<source media="(prefers-color-scheme: dark)" srcset="docs/brand/cblstk-lockup-dark.svg">
	<img alt="cblstk" src="docs/brand/cblstk-lockup-light.svg" width="440">
</picture>

# cblstk

Self-hosted, open-source Minecraft server panel. Servers sleep when empty and wake on join. Single Go binary.

**[Quick install](#quick-install)** · **[Wiki](https://git.h0stb3rry.org/cblstk/cblstk/wiki)** ·
**[Roadmap](#roadmap)** · **[Changelog](CHANGELOG.md)** · **[Contributing](CONTRIBUTING.md)**

> **Status:** early development, before 1.0. The latest release is v0.9.2. If yours is older than v0.5.3, update: that
> one is a [security fix](CHANGELOG.md).

## Features

| | |
|---|---|
| **[Servers](https://git.h0stb3rry.org/cblstk/cblstk/wiki/User-guide#servers)** | Create, upgrade and delete Vanilla, Fabric, Paper, Forge and NeoForge servers. Start and stop them, with a live console and stats in the browser |
| **[Sleep](https://git.h0stb3rry.org/cblstk/cblstk/wiki/User-guide#sleep)** | A server nobody plays on stops, and starts again when a player joins |
| **[Mods and modpacks](https://git.h0stb3rry.org/cblstk/cblstk/wiki/User-guide#mods-plugins-and-packs)** | Find, install, update and switch off mods, plugins, data packs and resource packs from [Modrinth](https://modrinth.com). Make a server from a modpack, and update it |
| **[Files](https://git.h0stb3rry.org/cblstk/cblstk/wiki/User-guide#files-and-properties)** | Browse, edit, upload and download a server's files, with a form for `server.properties` |
| **[Backups](https://git.h0stb3rry.org/cblstk/cblstk/wiki/User-guide#backups)** | By hand or on a schedule, and copied, [encrypted, off-site](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Admin-guide#off-site-backups): to S3 storage, over SFTP or to a Nextcloud |
| **[Users](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Admin-guide#users)** | A role per server, two-factor login, passkeys, and logging in with Forgejo, Codeberg or Nextcloud |
| **[Alerts](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Admin-guide#alerts)** | When a server crashes or a backup fails: by Telegram, ntfy, JSON to any address or in the browser |
| **[Isolation](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Admin-guide#files-units-and-logs)** | Each server is a systemd unit with a memory limit and a user of its own, and keeps running while cblstk restarts or updates |

## Quick install

You need:

- Linux with systemd, on amd64 or arm64, such as a Raspberry Pi 5
- a TLS reverse proxy on the same machine, such as Caddy or nginx
- the Java that your servers' Minecraft versions need

**1. Install cblstk.** Use your own address, and your proxy's group (`caddy`, or `www-data` for nginx on Debian):

```sh
curl -fsSLO https://raw.githubusercontent.com/cblstk/cblstk/v0.9.2/deploy/install.sh
curl -fsSLO https://raw.githubusercontent.com/cblstk/cblstk/v0.9.2/deploy/update.sh
sudo sh install.sh --public-url https://panel.example --proxy-group caddy
```

**2. Point the proxy at the panel.** For Caddy this is all; for nginx, see the
[Admin guide](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Admin-guide#nginx):

```caddyfile
panel.example {
	reverse_proxy unix//run/cblstk/panel.sock
}
```

**3. Add the first admin.** This prints a password, once. Log in with it:

```sh
sudo -u cblstk cblstk user add -data /var/lib/cblstk -name alice -admin
```

**To update later:** `sudo sh update.sh`. Servers keep running and players stay connected.

The [Admin guide](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Admin-guide#install) explains each step, and what a
Raspberry Pi needs for memory limits. Only want a look? [Try it](CONTRIBUTING.md#try-it-without-java) from source,
without Java.

## Documentation

| Read | To |
|---|---|
| [Admin guide](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Admin-guide) | install and run cblstk: proxy, updates, users, off-site backups, alerts |
| [User guide](https://git.h0stb3rry.org/cblstk/cblstk/wiki/User-guide) | use a server: your account, files, mods, backups, sleep |
| [Command line](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Command-line) | look up a command or a flag |
| [Changelog](CHANGELOG.md) | see what each release brought, and what to know before updating |
| [Contributing](CONTRIBUTING.md) | build cblstk and send a change |
| [Design](docs/design.md) and [plans](docs/plans) | see how it works inside, and why |

## Roadmap

```mermaid
flowchart TB
	subgraph first["Released: the basics"]
		direction LR
		M1["<b>v0.1</b><br>Start, stop,<br>live console"] --> M2["<b>v0.2</b><br>Accounts<br>and roles"]
		M2 --> M3["<b>v0.3</b><br>systemd,<br>Raspberry Pi"] --> M4["<b>v0.4</b><br>Backups<br>and sleep"]
	end
	subgraph second["Released: everyday use"]
		direction LR
		M5["<b>v0.5</b><br>Create and<br>upgrade servers"] --> M6["<b>v0.6</b><br>Files and<br>properties"]
		M6 --> M7["<b>v0.7</b><br>Mods and<br>modpacks"] --> M8["<b>v0.8</b><br>Passkeys,<br>other logins"]
		M8 --> M9["<b>v0.9</b><br>Alerts, off-site<br>backups"]
	end
	subgraph planned["Planned, in this order"]
		direction LR
		RS["<b>Restyle</b><br>A new look<br>for the panel"] --> M10["<b>M10</b><br>Java, installed<br>by cblstk"] --> M11["<b>M11</b><br>Docker<br>image"]
		M11 --> M12["<b>M12</b><br>Arch and<br>.deb packages"] --> R["<b>Relay</b><br>Play without port<br>forwarding"]
	end
	subgraph wanted["Wanted, no place yet"]
		direction LR
		I1["Several off-site<br>storages at once"] ~~~ I2["Uninstall<br>command"]
	end
	first --> second --> planned -.-> wanted

	classDef done fill:#9CCFD8,stroke:#56949F,color:#191724
	classDef next fill:#EF8E7A,stroke:#B4553F,color:#191724
	classDef idea fill:#E0DEF4,stroke:#908CAA,color:#191724,stroke-dasharray:5 4
	classDef lane fill:none,stroke:#908CAA
	class M1,M2,M3,M4,M5,M6,M7,M8,M9 done
	class RS,M10,M11,M12,R next
	class I1,I2 idea
	class first,second,planned,wanted lane
```

| Next | What it brings |
|---|---|
| **Restyle** | The panel looks like [cblstk.dev](https://cblstk.dev), with a sidebar, and tabs on a server's page |
| **M10** | Java for each server, downloaded by cblstk into its own directory, never system-wide. Can be turned off |
| **M11** | A Docker image |
| **M12** | Packages for Arch Linux (also on the AUR) and `.deb` |
| **[Relay](docs/relay-plan.md)** | Optional, near 1.0: players join a server behind a router without port forwarding, through a relay anyone can host |
| Wanted | Several off-site storages at once, such as Nextcloud and Cloudflare R2, each disconnected on its own |
| Wanted | A command that uninstalls cblstk, and asks what to do with the servers, backups and settings |

What is released is in the [changelog](CHANGELOG.md), with the plan of each milestone.

## Contributing

Pull requests, bugs and ideas are welcome on [Forgejo](https://git.h0stb3rry.org/cblstk/cblstk), written by hand or with
an AI agent. GitHub is a read-only mirror. Start with [CONTRIBUTING.md](CONTRIBUTING.md).

## License

AGPL-3.0, see [LICENSE](LICENSE).
