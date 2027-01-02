<picture>
	<source media="(prefers-color-scheme: dark)" srcset="docs/brand/cblstk-lockup-dark.svg">
	<img alt="cblstk" src="docs/brand/cblstk-lockup-light.svg" width="440">
</picture>

# cblstk

Self-hosted, open-source Minecraft server panel. Servers sleep when empty and wake on join. Single Go binary.

**[Quick install](#quick-install)** · **[Screenshots](#screenshots)** · **[Wiki](https://git.h0stb3rry.org/cblstk/cblstk/wiki)** ·
**[Roadmap](#roadmap)** · **[Changelog](CHANGELOG.md)** · **[Contributing](CONTRIBUTING.md)**

> **Status:** early development, before 1.0. The latest release is v0.9.2. If yours is older than v0.5.3, update: that
> one is a [security fix](CHANGELOG.md).

<picture>
	<source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/overview-dark.png">
	<img alt="A server's Overview: the tree of servers on the left, its console, and its memory and players in the last hour" src="docs/screenshots/overview-light.png">
</picture>

## Features

| | |
|---|---|
| **[Servers](https://git.h0stb3rry.org/cblstk/cblstk/wiki/User-guide#servers)** | Create, upgrade and delete Vanilla, Fabric, Paper, Forge and NeoForge servers. Start and stop them, with a live console and stats in the browser |
| **[Sleep](https://git.h0stb3rry.org/cblstk/cblstk/wiki/User-guide#sleep)** | A server nobody plays on stops, and starts again when a player joins |
| **[Mods and modpacks](https://git.h0stb3rry.org/cblstk/cblstk/wiki/User-guide#mods-plugins-and-packs)** | Find, install, update and switch off mods, plugins, data packs and resource packs from [Modrinth](https://modrinth.com). Make a server from a modpack, and update it |
| **[Files](https://git.h0stb3rry.org/cblstk/cblstk/wiki/User-guide#files-and-properties)** | Browse, edit, upload and download a server's files, in an editor with colors and, if you want, vim's keys. A form for `server.properties` |
| **[Backups](https://git.h0stb3rry.org/cblstk/cblstk/wiki/User-guide#backups)** | By hand or on a schedule, and copied, [encrypted, off-site](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Admin-guide#off-site-backups): to S3 storage, over SFTP or to a Nextcloud |
| **[Users](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Admin-guide#users)** | A role per server, two-factor login, passkeys, and logging in with Forgejo, Codeberg or Nextcloud |
| **[Alerts](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Admin-guide#alerts)** | When a server crashes or a backup fails: by Telegram, ntfy, JSON to any address or in the browser |
| **The panel** | On a desktop or a phone, dark or light, and all of it by keyboard if you like: `?` shows the keys |
| **[Isolation](https://git.h0stb3rry.org/cblstk/cblstk/wiki/Admin-guide#files-units-and-logs)** | Each server is a systemd unit with a memory limit and a user of its own, and keeps running while cblstk restarts or updates |

## Screenshots

The servers and players in them are made up.

<details>
<summary>The start page, with every server</summary>

<picture>
	<source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/servers-dark.png">
	<img alt="The start page: a card for each server with its state, players, memory, Start and Stop" src="docs/screenshots/servers-light.png">
</picture>

</details>
<details>
<summary>Mods</summary>

<picture>
	<source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/mods-dark.png">
	<img alt="The Mods tab: the installed mods with their versions, and those that are switched off" src="docs/screenshots/mods-light.png">
</picture>

</details>
<details>
<summary>Backups</summary>

<picture>
	<source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/backups-dark.png">
	<img alt="The Backups tab: the list of backups, and the schedule below it" src="docs/screenshots/backups-light.png">
</picture>

</details>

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

<pre>
<b>cblstk</b>
│
├── <b>Next, in this order</b>
│   ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/design.md#later-milestones-not-now">Several mods</a>          chosen in the search and installed at once
│   ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/design.md#later-milestones-not-now">M10</a>   Java            downloaded by cblstk for each server, never system-wide
│   ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/design.md#later-milestones-not-now">Uninstall</a>             a command that asks what to do with servers and backups
│   ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/design.md#later-milestones-not-now">M11</a>   Docker          an image
│   └── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/design.md#later-milestones-not-now">M12</a>   Packages        Arch Linux (also on the AUR) and .deb
│
├── <b>Ideas, no date yet</b>
│   ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/relay-plan.md">Relay</a>                 optional: play without port forwarding
│   ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/design.md#later-milestones-not-now">Several storages</a>      off-site backups to more than one place at once
│   └── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/design.md#later-milestones-not-now">Live demo</a>             a page to try the panel on before installing it
│
└── <b>Released</b>
    ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/plans/M1.md">v0.1</a>  First servers   start and stop a server, with a live console in the browser
    ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/plans/M2.md">v0.2</a>  Accounts        users, two-factor login and a role per server
    ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/plans/M3.md">v0.3</a>  Raspberry Pi    systemd units, memory limits, servers that outlive cblstk
    ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/plans/M4.md">v0.4</a>  Backups, sleep  scheduled backups, stats, servers that wake when you join
    ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/plans/M5.md">v0.5</a>  Creating        create, upgrade and delete servers for five loaders
    ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/plans/M6.md">v0.6</a>  Files           a file manager and a form for server.properties
    ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/plans/M7.md">v0.7</a>  Mods            mods, plugins, packs and modpacks from Modrinth
    ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/plans/M8.md">v0.8</a>  Logging in      passkeys, recovery codes, Forgejo, Codeberg, Nextcloud
    ├── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/plans/M9.md">v0.9</a>  Safety net      alerts, and encrypted off-site backups
    └── <a href="https://git.h0stb3rry.org/cblstk/cblstk/src/branch/main/docs/plans/restyle.md">v0.10</a> A new look      a tree of servers, tabs, keys, and an editor for files
</pre>

The links go to the plan of each milestone, or to what is decided so far. What each release brought is in the
[changelog](CHANGELOG.md).

## Contributing

Pull requests, bugs and ideas are welcome on [Forgejo](https://git.h0stb3rry.org/cblstk/cblstk), written by hand or with
an AI agent. GitHub is a read-only mirror. Start with [CONTRIBUTING.md](CONTRIBUTING.md).

## Made with

Each of these has a license that fits cblstk's own.

| In the browser | License | For |
|---|---|---|
| [ace-builds](https://github.com/ajaxorg/ace) | BSD-3-Clause | the file editor, with its vim keys |
| [htmx.org](https://github.com/bigskysoftware/htmx) | 0BSD | pages that change without a reload |
| [@xterm/xterm](https://github.com/xtermjs/xterm.js) | MIT | the console |
| [@xterm/addon-fit](https://github.com/xtermjs/xterm.js/tree/master/addons/addon-fit) | MIT | the console's size |
| [qrcode-generator](https://github.com/kazuhikoarase/qrcode-generator) | MIT | the QR code for two-factor login |
| [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono) | OFL-1.1 | all text |
| [Nerd Fonts](https://github.com/ryanoasis/nerd-fonts) | MIT, and those of the icons in it | the icons |

| In the binary | License | For |
|---|---|---|
| [filippo.io/age](https://github.com/FiloSottile/age) | BSD-3-Clause | encrypting off-site backups |
| [github.com/a-h/templ](https://github.com/a-h/templ) | MIT | the pages' templates |
| [github.com/coder/websocket](https://github.com/coder/websocket) | ISC | the live console |
| [github.com/coreos/go-oidc/v3](https://github.com/coreos/go-oidc) | Apache-2.0 | logging in with Forgejo, Codeberg or Nextcloud |
| [github.com/go-webauthn/webauthn](https://github.com/go-webauthn/webauthn) | BSD-3-Clause | passkeys |
| [github.com/pkg/sftp](https://github.com/pkg/sftp) | BSD-2-Clause | off-site backups over SFTP |
| [github.com/yuin/goldmark](https://github.com/yuin/goldmark) | MIT | the descriptions of mods |
| [golang.org/x/crypto](https://cs.opensource.google/go/x/crypto) | BSD-3-Clause | passwords and SSH |
| [golang.org/x/net](https://cs.opensource.google/go/x/net) | BSD-3-Clause | reading HTML |
| [golang.org/x/oauth2](https://cs.opensource.google/go/x/oauth2) | BSD-3-Clause | logging in with Forgejo, Codeberg or Nextcloud |
| [modernc.org/sqlite](https://gitlab.com/cznic/sqlite) | BSD-3-Clause | the database |

## License

AGPL-3.0, see [LICENSE](LICENSE).
