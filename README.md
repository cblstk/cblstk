<picture>
	<source media="(prefers-color-scheme: dark)" srcset="docs/brand/cblstk-lockup-dark.svg">
	<img alt="cblstk" src="docs/brand/cblstk-lockup-light.svg" width="440">
</picture>

# cblstk

Self-hosted, open-source Minecraft server panel. Servers sleep when empty and wake on join. Single Go binary.

> **Status:** early development, before 1.0. Milestones M0 to M9 are done; the latest release is
> v0.9.2, whose encrypted [off-site backups](#off-site-backups) can also go to a Nextcloud, checked on a
> Raspberry Pi 5, or to a machine with SFTP. Update if yours is older than v0.5.3, a
> [security fix](#updating). See the [roadmap](#roadmap).

What works today:

- **Servers:** create, upgrade and delete them (Vanilla, Fabric, Paper, Forge, NeoForge), in the
	panel or from the command line; start and stop them, with a live console and stats in the browser
- **Files:** browse, edit, upload and download a server's files, and set `server.properties` in
	a form
- **Mods and packs:** find, install, update, switch off and remove mods, plugins and data packs
	from [Modrinth](https://modrinth.com), choose a resource pack, and create a server from a
	modpack and update it
- **Users:** local accounts, two-factor login with recovery codes, passkeys, logging in with
	Forgejo, Codeberg or Nextcloud, and per-server roles
- **Backups and sleep:** back worlds up by hand or on a schedule; a server nobody plays on
	sleeps until a player joins
- **Off-site backups:** every backup is copied, encrypted, to S3 storage such as Backblaze B2 or Cloudflare R2,
	to a machine with SFTP or to a Nextcloud, and can be restored on a new machine
- **Alerts:** when a server crashes or a backup fails, by Telegram, ntfy, JSON to any address
	or a notification in the browser
- **Running it:** on a systemd machine, such as a Raspberry Pi, each server is its own unit with
	a memory limit and a user of its own, and keeps running when cblstk restarts. The panel listens
	on loopback or on a Unix socket, behind a TLS reverse proxy

Not there yet: a Docker image.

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
`stop` so Stop escalates to SIGTERM after the stop timeout, and `FAKEMC_PLAYERS=0` answers status
pings with that many players online. To watch a server sleep, run `FAKEMC_PLAYERS=0 go run
./cmd/cblstk all`, set "Sleep after" to 1 under demo's Sleep and backups, and start it: about a
minute later it sleeps, and the server list of a Minecraft client pointed at `localhost` shows
"Sleeping - join to wake it up". Joining wakes it.

To try the systemd runner, run the servers as units of your own user manager
(`systemctl --user`) instead of as children of cblstk:

```sh
make dev-demo dev-systemd     # dev-systemd installs the server unit in $XDG_RUNTIME_DIR, cleared at logout
go run ./cmd/cblstk all -runner systemd-user
```

Start demo, then stop cblstk with Ctrl-C: demo keeps running (`systemctl --user status
cblstk-server@1`). Run cblstk again and the console shows demo's history, still running. Stop
it from the panel, or with `systemctl --user stop 'cblstk-server@*'`.

## Create, upgrade and delete servers

An admin creates a server with New server on the servers page: a name, a loader, a Minecraft
version, memory, port, Java and, if someone else should run it, an owner. cblstk downloads the
software from the loader's own site, checks it against the site's hash where there is one, and
writes `eula.txt`, which is why the form asks you to accept the
[Minecraft EULA](https://aka.ms/MinecraftEULA).

| Loader | Versions | What is installed |
|---|---|---|
| Vanilla | 1.2.5 and later | Mojang's server jar |
| Fabric | what Fabric supports | the latest stable loader (Fabric publishes no hash: HTTPS only) |
| Paper | what Paper supports | the latest stable build, else the latest beta, else the latest alpha |
| Forge | 1.17 and later | the recommended build, else the latest |
| NeoForge | 1.20.2 and later | the latest build that is not a beta, else the latest |

Some versions have no stable build yet: only betas or alphas on Paper and NeoForge, or none that
Forge recommends. The form says so as soon as you choose such a version, and asks you to tick a
box before it creates or upgrades a server with one.

Forge and NeoForge come as an installer. It runs once, on the first start after an install or
an upgrade, with its output on the console, so that start takes longer.

**Java.** cblstk does not install Java. The form and the server page say which version a
Minecraft version needs; install that one, and give its path under Java if it is not the `java`
on the PATH.

**Change.** An owner renames a server in any state, and upgrades a stopped one to a newer
Minecraft version, or to a newer build for the version it has. Never to an older one: Minecraft
cannot load a world that a newer version saved. Back up first, since going back means restoring
a backup. Admins also change memory, port and Java. If a download fails the server page says so,
and Install again retries it.

**Delete.** An admin deletes a server that is not running by typing its name. Its world, its
files and all its backups on this machine are gone for good. Its hours of use are kept, and so are
[off-site copies](#off-site-backups) of its backups, until an admin deletes them.

The same from the command line, through the running cblstk, as the user it runs as:

| Command | Does |
|---|---|
| `server versions -loader L` | list the Minecraft versions a loader has |
| `server create -name N -loader L -version V -accept-eula [-accept-unstable] [-mem MB] [-port P] [-owner U] [-java PATH] [-java-args ARGS]` | create a server and wait until it is installed |
| `server edit -id ID [-name N] [-version V [-accept-unstable]] [-mem MB] [-port P] [-java PATH] [-java-args ARGS]` | rename, upgrade or change a server |
| `server install -id ID` | install its software again |
| `server delete -id ID -confirm NAME` | delete a server, its world and its backups |
| `server list` | list servers and their ids |

```sh
go run ./cmd/cblstk server create -name survival -loader fabric -version 26.3 -port 25566 -accept-eula
```

They reach cblstk on `control.sock` in the data directory, which only its own user can use, so
they need the same `-data` as `cblstk all`.

## Add a server with your own jar

For software cblstk does not install, put the server jar in its own directory under `dev-data/servers/` and register it:

```sh
mkdir -p dev-data/servers/survival            # copy server.jar here and accept eula.txt
go run ./cmd/cblstk server add -name survival -jar server.jar -mem 4096
go run ./cmd/cblstk server list
```

`-java` picks the Java binary (default `java` on the PATH), `-java-args` adds JVM flags and
`-port` is the server's port (default 25565; no two servers can share one, so add `-port 25566`
if the demo server has it). The panel runs
`java [args] -Xmx<mem>M -jar <jar> --port <port> nogui` in the server directory, so `--port` wins
over `server-port` in `server.properties`: the port the panel shows is the one the server
listens on, which is the one cblstk holds while the server sleeps. Such a server can be edited
and deleted like any other, but not upgraded: its jar is yours.

## Users and roles

There is no default account and no set-up page. The first admin comes from the command line,
which needs the data directory, as every `cblstk user` command does:

```sh
go run ./cmd/cblstk user add -name alice -admin     # prints a generated password, once
```

Passwords are generated (26 random characters) and shown once; change yours on the Account page, where
you can also turn on [two-factor login and add passkeys](#two-factor-login-and-passkeys). The same
commands are the way back in when an admin is locked out:

| Command | Does |
|---|---|
| `user add -name N [-admin]` | add a user, with a generated password |
| `user list` | list users |
| `user passwd -name N` | give a user a new generated password, remove their passkeys and links to login providers, and end their sessions |
| `user reset-totp -name N` | turn off a user's two-factor login, which deletes their recovery codes |
| `user disable -name N`, `user enable -name N` | disable a user (ending their sessions), or enable them |
| `user grant -name N -server S -role R`, `user revoke -name N -server S` | give or take a role on a server |

Each user sees only the servers they have a role on:

- **viewer**: the server, its state, its stats and its console output
- **operator**: also start, stop, console commands, the list of backups and Back up now
- **owner**: also rename and upgrade the server, see and change its files and properties,
	download, restore and delete backups and their off-site copies, the sleep and backup settings, and granting and revoking viewer and operator, in the server page's Access section

A backup holds everything in the server's directory, `server.properties` and any RCON password
included, which is why only owners may download one, or see the server's files.

**An owner can run code on the machine:** a jar they upload runs when the server next starts.
Installed with systemd, it runs as that server's own user, without access to the other servers or
the panel. With the process runner (`cblstk all` without `-runner systemd`) it runs as the user
cblstk runs as, and can do whatever that user can. Give owner there only to people you would
give that user's shell.

Admins see and do everything on every server, create and delete servers, change their memory,
port and Java, grant and revoke owner, and manage users on the
Users page. Users are disabled, never deleted, so the audit log keeps who did what.

### Two-factor login and passkeys

Both are on the Account page, and every change there asks for the password. The username and
password always keep working, so no lost device locks anyone out for good.

**Two-factor login** asks for a code from an authenticator app at every login. Turning it on also
makes ten **recovery codes**, shown once: each works once in place of the app's code, under "Lost
your phone?" at the login. Keep them somewhere that isn't the phone. The page says how many are
left and makes new ones, which ends the old. If you turned two-factor login on before v0.8.0, make
some now.

**Passkeys** log you in without a username, password or code: the phone, computer or security key
asks for its PIN, a fingerprint or a face instead. Good to know:

- They need the panel's `https` [public URL](#behind-a-reverse-proxy) with a name, not an IP
	address. Without a public URL they work at `http://localhost:8080`, but not at
	`http://127.0.0.1:8080`
- They belong to the panel's host name: if it gets another one, log in with the password and add
	new ones
- The page needs JavaScript and a browser from 2025 or later; in an older one the button isn't there
- Lost the device? Remove its passkey on the Account page, which also ends your other sessions. An
	admin's "Reset password" removes all of a user's passkeys, and the browsers they get
	[alerts](#alerts) in

### Logging in with Forgejo, Codeberg or Nextcloud

An admin can let users log in with an account they have elsewhere: Users page, **Login providers**.
Several at once are fine, and each gets a button on the login page. The password keeps working, so if
a provider is down, only its button fails. The machine that runs cblstk must reach the provider over
`https`, and like passkeys this works only at the panel's
[public URL](#behind-a-reverse-proxy), if it has one.

1. Copy the callback address that the page shows under "Add a provider"
2. Make an OAuth2 application at the provider, with that callback address:
	- **Forgejo:** as any user, in Settings, Applications (`/user/settings/applications`), or for the
	  whole instance, as its admin, at `/admin/applications`. Keep it a confidential client. The secret is
	  shown only once
	- **Codeberg** is a Forgejo: the same, at <https://codeberg.org/user/settings/applications>
	- **Nextcloud** needs the app [OIDC Identity Provider](https://github.com/H2CK/oidc). Add a
	  confidential client in Administration settings, in the app's own section, with RS256, its default,
	  for signing
3. Back on the page, enter the provider's address (such as `https://codeberg.org`), a name for the button,
	and the client ID and secret

If the page says that no login provider answers there, look at what the provider says of itself. It must
be JSON, and its `issuer` the address you entered:

```sh
curl -L https://cloud.example/.well-known/openid-configuration
```

For Nextcloud, the web server has to pass that address on to
`/index.php/.well-known/openid-configuration`, where the app answers.

**Who gets in:** only users who have linked their account, on their Account page, with password and
code. From then on that login asks for neither: the provider decides what it asks for. With "Make an
account for everyone who logs in with it", anyone with an account there gets one here at the first login,
which sees no server until someone gives it a role. **Leave that off where anyone can register, as at
Codeberg.** A username that is taken here is never merged: that user links the two instead.

An account made this way has no password, so its Account page can change nothing. An admin's "Reset
password" gives it one, and keeps its link; for everyone else it removes their links.

The address of a provider can't be changed later: remove it and add it again. Removing it removes
everyone's link to it and logs them out. Whoever has no password then needs one from an admin.

## Files and properties

Owners and admins find Properties and Files at the top of the server page.

**Properties** is a form for the settings in `server.properties` that cblstk knows and the
server's version has; the rest of the file is kept as it is, and can be edited as text. Before a
server's first start the form offers a few settings that matter then, such as the world's seed.
The port is not among them: an admin sets it on the server page.

**Files** browses the server's folder. Text files up to 1 MiB open in an editor; any file can be
downloaded, and files up to 1 GiB each uploaded, as long as 1 GiB stays free on the disk. If a
file changed after you opened it, saving is refused and your text stays on the page. Links are
listed but never followed.

While the server runs, files can be added and edited, and take effect at its next start.
Renaming, deleting, and changing a world or the lists Minecraft rewrites itself (operators,
whitelist, bans) need it stopped; a world's `datapacks` folder doesn't. Changes and downloads
are in the audit log, by path.

**After an upgrade** the old jar stays, and so does what the old version unpacked. Files then
offers to delete them. The next start unpacks or downloads again what it needs, so it takes longer.

## Mods, plugins and packs

The server page of a server that cblstk installed links to its mods (Fabric, Forge, NeoForge),
plugins (Paper), data packs and resource pack, for its owners and for admins. Everything comes
from [Modrinth](https://modrinth.com).

- **Search** starts with the most popular, and can be narrowed to Modrinth's own categories and
	sorted as on Modrinth: by relevance, downloads, followers, newest or recently updated. It
	shows only what has a version for the server's software and Minecraft version, and says whether players need a mod too. Mods that do nothing on a server are left out, and so are
	those whose authors marked them so by mistake: upload such a jar in the file manager
- **A project's page** has what its author wrote about it, with images, its gallery, the
	changelogs of the versions that fit the server, its authors and licence, and links to its source
	code, issues, wiki and Discord. The panel fetches the images from Modrinth, so your browser
	asks nobody else for them. An image from another site is shown as a link
- **Install**, at the top of that page, offers the newest release, or the newest beta or alpha if there is no release. The
	page says so, and lists what the mod needs, which is installed along, and what it
	does not work with. It works while the server runs, and counts from the next start
- **Update and remove** need the server stopped. An update also installs what the new version
	newly needs. Nothing is updated on its own
- **Update everything** lists what is newer for the whole server - mods or plugins, data packs and
	the resource pack - and installs it with one button
- **Switch off** keeps a mod, plugin or data pack without using it, until you switch it on again.
	The server must be stopped. The file gets `.disabled` after its name, as other launchers do it,
	and stays switched off when it is updated
- **Upgrading Minecraft:** the upgrade form lists what has nothing for the version you choose.
	It warns; it does not stop you, and it does not update the mods: do that after the upgrade
- **The resource pack** is a setting in `server.properties`. Players download it from Modrinth
	when they join, and you choose whether they may refuse it

**A modpack** makes a new server: on the New server page an admin follows Make it from a modpack,
searches, picks a version on the pack's page and fills in the usual form. The pack decides the
loader and the Minecraft version. cblstk downloads its mods, checks each against its hash, and
adds the settings the pack brings; what only players need is left out.

- **Players need the pack too**, in most cases: they install the same version in their launcher
- **Memory:** packs want more than a plain server. Their pages often say how much
- **If the install fails**, Retry on the server's page installs the same version again. The first
	start ends that: from then on the server is like any other, and so its files are yours to change
- **Not every pack works.** One with files from outside Modrinth is refused, and so is one for a
	loader cblstk doesn't install, such as Quilt. A pack is at most 1 GiB, and 4 GiB with
	all its files

**Updating a modpack:** a server made of one has a Modpack page. It lists the pack's newer versions
and, for the one you pick, what changes: the loader's build, the Minecraft version, and the mods
added, updated and removed. The server must be stopped, and is backed up first unless you say otherwise.

- **Your changes:** files and mods that you added stay, mods that you removed stay away, and mods
	that you switched off stay off. If you changed a file that the new version changes too, the
	server gets the pack's, and yours is kept beside it as `<name>.old`. `server.properties`, the
	player lists and the world itself are not touched
- **If a download or the backup fails**, the server is as it was. If the update was cut short while
	it changed files, the page offers to finish it, and the server doesn't start before
- **Not every version is offered:** only newer ones for the same loader, and none for an older
	Minecraft version. If the version you have, or the one the server was made of,
	is no longer on Modrinth, cblstk can't tell the pack's
	files from yours, and doesn't update
- **Restoring a backup** from before the update brings the pack's old files back, but not the
	loader's old build or the old Minecraft version. cblstk knows which version the files are, so you
	can update again

Two things to know:

- **Modrinth sees your files' hashes.** cblstk keeps no list of what it installed: it asks
	Modrinth which project each file is, by its SHA-512. So it recognises what you uploaded
	yourself, and Modrinth is sent the hashes of the private ones too, though never the files. It
	asks when the page or the upgrade form is opened, or content is installed or updated
- **A mod is code.** Under systemd it stays in the server's sandbox; with the process runner
	it runs as the user cblstk runs as. Install only what you trust

If a download fails, nothing in the server has changed; `journalctl -u cblstk` says why.

## Stats, backups and sleep

**Stats.** The server page shows memory, CPU (a share of the whole machine), players online,
uptime and the hours the server ran this month, with graphs of memory and players over the
last hour. cblstk samples every 10 s and keeps the last hour in memory, so a restart of cblstk
starts the graphs over. Players come from a status ping to `127.0.0.1` on the server's port.

**Backups.** Operators back a world up with Back up now. Under Sleep and backups an owner sets
"back up every N hours" (0 is off, the default; up to 168) and "keep the last K" (default 7):
the panel checks every minute, skips a server that has not run since its last backup, and
deletes the oldest scheduled backups beyond K. Manual backups stay until an owner deletes them.
A running server is told `save-off` and `save-all flush` first and backed up once it logs that
it saved, then `save-on`; a server that does not answer within 2 minutes is not backed up. A
restore replaces the whole world, and only while the server is stopped, crashed or sleeping.
The Backups section says when the last backup or restore finished, or that it failed (the
log says why).
Backups are gzipped tar files in `backups/<id>/` of the data directory, written whole or not at
all. One may take at most `-backup-max-mb` (of `cblstk all`, default 10240), and a backup stops
while the disk has less than 1 GiB free. They are on the same machine as the worlds: set up
[off-site backups](#off-site-backups) too.

**Sleep.** An owner sets "sleep after N minutes empty" (0 is off, the default; up to 1440). A
server whose status ping has said "nobody on" for that long is stopped, and cblstk listens on
its port instead: the server list shows "Sleeping - join to wake it up", and a player who joins
is told to join again in a minute while the server starts. Any login wakes it: cblstk cannot
read `whitelist.json`. A server whose player count cannot be read (it does not answer the
ping, or `server-ip` binds it to another address) never sleeps. Stop on a sleeping server
lets the port go; a server that was sleeping when cblstk stopped sleeps again when it starts.

## Off-site backups

A dead disk takes the worlds and their backups. cblstk can copy every finished backup to storage elsewhere: one
place at a time, over S3, SFTP or WebDAV. An admin sets it up on the Users page, **Off-site backups**. For all three:

| Field | What it is |
|---|---|
| Passphrase | 12 characters or more. The copies are encrypted with it |
| Keep | How many scheduled copies of each server to keep; manual ones stay until deleted |

**S3**, such as Backblaze B2, Cloudflare R2 or a Garage of your own:

| Field | What it is |
|---|---|
| Address | The service's own, without the bucket, such as `https://s3.eu-central-003.backblazeb2.com`. `https`, or `http` on the same machine |
| Region | As the service names it: `auto` for Cloudflare R2, which the form begins with, usually `garage` for [Garage](https://garagehq.deuxfleurs.fr) |
| Bucket, access key, secret key | Take a bucket and a key for this alone. The key must read, write, list and delete |

On Backblaze B2 a deleted copy is only hidden, and still paid for, unless the bucket has the
[lifecycle rule](https://www.backblaze.com/docs/cloud-storage-lifecycle-rules) "Keep only the last version of the
file".

**SFTP**, a machine with an SSH server, such as a NAS:

| Field | What it is |
|---|---|
| Host, port, user | Take a user for this alone |
| Folder | In the user's home folder, or a whole path such as `/srv/backups`. It must be there already |
| Password | Leave it empty to have cblstk log in with a key of its own |

1. Press "Find the machine". cblstk asks it for its key, without logging in or sending the password
2. Check that the fingerprint on the page is that of your machine. On the machine itself,
	`for f in /etc/ssh/ssh_host_*_key.pub; do ssh-keygen -lf $f; done` shows it
3. Without a password, add the line that the page shows to the user's `.ssh/authorized_keys` there
4. Type the passphrase and press "Copy backups there"

If the machine shows another key later, nothing is sent to it, and that is an [alert](#alerts). If you know why its key
changed, find the machine again and confirm the new one.

**WebDAV**, tested with Nextcloud only:

| Field | What it is |
|---|---|
| Address, with the folder | For Nextcloud `https://cloud.example.com/remote.php/dav/files/your-name/folder`. The folder must be there already. `https`, or `http` on the same machine |
| User, password | For Nextcloud an app password, which you make in its settings under Security |

A deleted copy goes to Nextcloud's trash bin, where it takes space until that is emptied: after 30 days, or earlier when
space is short.

For all three:

- **Keep the passphrase somewhere else too**, such as in a password manager. Without it the copies are lost with
	the machine. cblstk stores it, and the secret key or password, in its database as they are, since it needs them to copy: this
	protects the copies from whoever runs the storage, not from someone who has the machine
- cblstk looks for new backups every minute and copies the newest first, one at a time. A failure is tried again,
	after an hour at most, and is an [alert](#alerts)
- The server page says of each backup if it is copied. An owner restores or deletes copies there, and can switch
	copying off for the server under Sleep and backups
- Deleting a backup or a server leaves its copies, as protection against mistakes
- The page says how much space the copies of the servers here take, and **Older copies** says it of those that no server
	here has. What a storage keeps of deleted copies is not in it
- A restore first stores the whole copy and checks it. A damaged copy, a wrong passphrase or a connection that breaks
	leaves the world as it was. Opening a copy takes 256 MiB of memory for a moment

**After losing the machine**, install cblstk on another one and set up the same storage. Create a server with the same
loader and version, then restore its copy into it from **Older copies**, on the page Off-site backups. Users, settings
and cblstk's own database are not in the copies.

A copy is a gzipped tar in the [age](https://age-encryption.org) format, so it opens without cblstk too:
`age -d COPY.tar.gz.age | tar xz` asks for the passphrase.

## Alerts

cblstk can tell you when a server crashes and when a scheduled backup or an off-site copy fails, and tells
you once more when it works again. A failure that repeats is one alert. Admins choose where alerts go on the Users page,
**Alerts**; each place gets the alerts of all servers, and has a button that sends it a test.

| Where | What it needs |
|---|---|
| Telegram | A bot of its own, made with [@BotFather](https://t.me/BotFather). Paste its token, open the link that the page shows (to a chat with the bot, or to add it to a group), then press "Find my chat" |
| [ntfy](https://ntfy.sh) | The topic's address, on ntfy.sh or your own server, and an access token if it wants one. On ntfy.sh whoever guesses the topic's name reads your alerts |
| Any address | It gets a POST of JSON with `event`, `server`, `time` and `text`: for Home Assistant, n8n or a script |
| A browser | Press "Notify this browser" in each. It works with the panel closed |

- **Browsers** show notifications only for the panel at its `https` [public URL](#behind-a-reverse-proxy),
	or at `http://localhost`. On an iPhone or iPad, first add the panel to the home screen and open it from
	there. The alert goes through the push service of the browser's maker, which can't read it. Some
	browsers have no such service, such as ungoogled-chromium
- A browser belongs to the admin who added it, and gets nothing once they are disabled or no longer an admin
- Addresses must be `https`, or `http` on the same machine. Each alert is tried three times, and the page
	says how the last one went
- cblstk stores tokens and addresses in its database as they are, since it needs them to send. The page
	never shows them again
- **If cblstk itself or its machine is down, nothing is sent.** Have a monitor on another machine, such as
	Uptime Kuma, ask for the login page
- After a restart of cblstk, a failure may be reported once more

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
be any address, but keep it on loopback so that the proxy is the only way in. On loopback, though,
any local process can reach the panel and set `X-Forwarded-For` as the proxy would. A Unix
socket that only the proxy can open closes that gap, and is what the installed service uses
(see [Run it as a service](#run-it-as-a-service-raspberry-pi-or-any-systemd-machine)):

```sh
cblstk all -addr unix:/run/cblstk/panel.sock -socket-group caddy -public-url https://panel.example
```

Started by hand like this, cblstk runs the servers as its own user: a malicious mod or plugin
could read the panel's database and the other servers. For a panel others can reach, use the
[installed service](#run-it-as-a-service-raspberry-pi-or-any-systemd-machine), which gives each
server a user of its own.

On the socket only the public host is accepted in `Host`, and every request's last
`X-Forwarded-For` entry is the client.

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
		proxy_set_header Host $http_host;   # as the browser sent it, with its port
		proxy_set_header X-Forwarded-For $remote_addr;   # replaces whatever the client sent
		proxy_http_version 1.1;
		proxy_set_header Upgrade $http_upgrade;
		proxy_set_header Connection $connection_upgrade;
		proxy_read_timeout 1h;   # a quiet console; it reconnects after a timeout anyway
		client_max_body_size 0;   # uploads: nginx refuses more than 1 MB; cblstk has its own limits
		proxy_request_buffering off;   # pass an upload on as it comes, not from a temporary file
	}
}
```

Without `proxy_set_header Host $http_host` the console's WebSocket is refused, and so is every
form from a browser that does not send Fetch Metadata. `$host` would do on port 443, but it drops
the port: with a public URL like `https://panel.example:8443`, cblstk would refuse every request. Without the `X-Forwarded-For` line, nginx
passes on whatever the client sent there, so a client could choose the address its login attempts
count against.

## Run it as a service (Raspberry Pi, or any systemd machine)

`deploy/install.sh` installs cblstk as `cblstk.service`, running as its own `cblstk` user, with
the systemd runner: each server runs as `cblstk-server@<id>.service`, as a user systemd makes for
it (`cblstk-s<id>`), with a memory limit, no swap, and no access to the other servers' files or
the panel's database. A polkit rule, with a D-Bus policy for cleaning up, lets the `cblstk` user
start, stop and clean up those units and no others; a small unit that runs as root,
`cblstk-limit@<id>-<MB>.service`, sets a server's memory limit before each start. The panel listens on a Unix socket, `/run/cblstk/panel.sock`, that only the reverse
proxy's group can open, so no other local process can reach it or choose the address its login
attempts count against.

It needs systemd, polkit 0.106 or later (Raspberry Pi OS and Debian 12 have it) and a TLS
reverse proxy on the same machine. Servers need the Java their Minecraft version asks for (the panel
says which). The memory limit needs the kernel's
memory controller, which a Raspberry Pi's kernel leaves off: without it install.sh warns, and
servers run with no limit but java's heap. To turn it on, add `cgroup_enable=memory
cgroup_memory=1` to the one line in `/boot/firmware/cmdline.txt` and reboot.

```sh
sudo apt install openjdk-21-jre-headless   # or the version your servers need
curl -fsSLO https://raw.githubusercontent.com/cblstk/cblstk/v0.9.2/deploy/install.sh
curl -fsSLO https://raw.githubusercontent.com/cblstk/cblstk/v0.9.2/deploy/update.sh
sudo sh install.sh --public-url https://panel.example --proxy-group caddy
sudo -u cblstk cblstk user add -data /var/lib/cblstk -name alice -admin
```

install.sh downloads the latest release for this machine (or `--version vX.Y.Z`), checks it
against the release's `SHA256SUMS`, and installs `/usr/local/bin/cblstk`, the units, the polkit
rule, the D-Bus policy, the `cblstk` user and `/etc/cblstk/cblstk.env`, then starts `cblstk.service`. It writes
only paths named `cblstk` and never replaces a file it did not write. `--proxy-group` is the
group the proxy runs as (`caddy` for Caddy, `www-data` for nginx on Debian); cblstk joins it to
give the socket to it. Run install.sh again to change the URL or the group.

cblstk's commands keep their data in `./dev-data` unless told otherwise, so on an installed
system run them as the `cblstk` user with `-data /var/lib/cblstk`, as above.

Point the proxy at the socket. Caddy:

```caddyfile
panel.example {
	reverse_proxy unix//run/cblstk/panel.sock
}
```

nginx: the `map` and `server` blocks from [Behind a reverse proxy](#behind-a-reverse-proxy),
with this `proxy_pass` in place of the one to `127.0.0.1:8080`. The service listens only on
the socket, so with the other one nginx answers 502:

```nginx
		proxy_pass http://unix:/run/cblstk/panel.sock;
```

### Servers under systemd

Servers created in the panel, or with `sudo -u cblstk cblstk server create -data /var/lib/cblstk`,
need nothing more. The rest of this section is how their files are laid out, and how to add a
server with a jar of your own.

A server's directory under `/var/lib/cblstk/servers` is its template: the jar and the files it
starts with (`eula.txt`, `server.properties`, `mods/`). The first start copies it into the
server's own world directory, `/var/lib/private/cblstk-servers/<id>`; later starts copy only a
changed jar, so the world, and any edit made to it, belong to the server. Each server needs a
port of its own, which cblstk passes to it as `--port`. Templates stay private to the `cblstk` user: cblstk
hands each server its own template when it starts, so no server can read another's files,
and a template may hold secrets such as an RCON password:

```sh
sudo install -d -o cblstk -g cblstk -m 0700 /var/lib/cblstk/servers/survival
sudo install -o cblstk -g cblstk -m 0600 server.jar eula.txt server.properties /var/lib/cblstk/servers/survival/
sudo -u cblstk cblstk server add -data /var/lib/cblstk -name survival -jar server.jar -mem 4096 -port 25566
```

`-port` is the server's port (the default is 25565); `server-port` in `server.properties` no
longer matters.

`-mem` is the Java heap; the unit's memory limit is the heap plus a quarter of it, at least
512 MB, for the JVM's own memory. A server that goes over it is killed and shows as crashed.
To change a server's settings after its first start, edit them in its world directory as root
with an editor, then restart it from the panel. Not with `sed -i`, which leaves a new file owned
by root that the server cannot write. Logs are in the journal: `journalctl -u cblstk` and `journalctl -u
cblstk-server@<id>`.

Backups and restores run in a second unit per server, `cblstk-files@<id>.service`, as the
server's own user, so cblstk never reads a world itself; `journalctl -u cblstk-files@<id>` says
why one failed.

### Updating

```sh
sudo sh update.sh            # the latest release, or: sudo sh update.sh v0.9.2
```

update.sh is `install.sh --update`: it downloads and checks the release, swaps the binary,
reinstalls the units and restarts `cblstk.service`. Servers keep running and players stay
connected; cblstk takes them back, console history included, when it starts.

**When a new version is out** (from v0.7.3 on), the start page tells admins, with a link to the
release and, on a system install, the commands to run. cblstk never updates itself: that takes
root, which it doesn't have. To know, it asks GitHub for the latest release when it starts and once
a day. GitHub sees your machine's address and the name cblstk, not which version you run. Only a
release asks, not a build of your own between two releases.

An admin can turn this off, and on again, at the bottom of the start page. It is on when cblstk
starts for the first time, so a new install asks once before anyone can turn it off.

**Updating from v0.3 to M4's release:** cblstk now starts each server with `--port`, the port
`cblstk server list` shows, and that wins over `server-port` in `server.properties`. Before
updating, check each server's two ports match: one that differs moves to the panel's port at
its next start. The update also installs
`cblstk-files@.service`, which backups need.

**Updating to M5's release:** deleting servers needs v0.5.2 or later, and the polkit rule and the
D-Bus policy that its own update.sh and install.sh put in place: get the new scripts first (`git
pull`). An older script, or a binary swapped by hand, leaves the policy out, and cblstk then
cannot delete servers.
Servers added before keep working as they are.

**Security fix in v0.5.3:** on a system install of v0.3.0 to v0.5.2, someone who had already taken
over the `cblstk` process could, depending on the systemd version, become root.
Servers and mods could not do it directly. Update if you installed cblstk with install.sh.

**Updating to v0.5.3:** get the new scripts first here too (`git pull`): this release adds
`cblstk-limit@.service`, and cblstk does not start without it. If an older script left it out,
`journalctl -u cblstk` says so, and running the new update.sh puts it right; servers keep
running meanwhile.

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
| [M3](docs/plans/M3.md) | The systemd runner (memory limit and a dedicated user per server), servers that outlive cblstk, the panel on a Unix socket, install.sh and update.sh | done, released as v0.3.0; v0.3.1 fixes what the first install on a Pi found |
| [M4](docs/plans/M4.md) | Backups, server stats, servers that sleep when empty and wake on join | done, released as v0.4.0; v0.4.1 and v0.4.2 fix live backups and the backup buttons |
| [M5](docs/plans/M5.md) | Creating (Vanilla, Fabric, Paper, Forge, NeoForge, the jar downloaded), editing, upgrading and deleting servers, in the panel and the CLI | done, released as v0.5.0; v0.5.2 fixes deleting servers on a system install; v0.5.3 is a security fix |
| [M6](docs/plans/M6.md) | Server files: a `server.properties` editor and a file manager | done, released as v0.6.0 |
| [M7](docs/plans/M7.md) | Modrinth: mods, plugins, data packs and resource packs (v0.7.0), then fuller project pages (v0.7.1) and modpacks (v0.7.2) | done, released as v0.7.0, v0.7.1 and v0.7.2 |
| [v0.7.3](docs/plans/v0.7.3.md) | Sorting Modrinth's search (most downloads, newest and so on), and a notice for admins when a new cblstk is out, with the commands that update it and a button to turn it off | done, released as v0.7.3 |
| [v0.7.4](docs/plans/v0.7.4.md) | Mods: switch one off without removing it, update everything at once (mods or plugins, data packs and the resource pack), update a server's modpack | done, released as v0.7.4 |
| [M8](docs/plans/M8.md) | Logging in: recovery codes and passkeys (v0.8.0), then OIDC with Forgejo, Codeberg and Nextcloud (v0.8.1) | done, released as v0.8.0 and v0.8.1 |
| [M9](docs/plans/M9.md) | Alerts, such as for a crashed server, by Telegram, ntfy, JSON or browser notification (v0.9.0), then encrypted off-site backups to S3 (v0.9.1), SFTP and Nextcloud (v0.9.2) | done, released as v0.9.0 and v0.9.2, which has all of v0.9.1: that was never released on its own |
| M10 | Java for each server, downloaded by cblstk into its own directory, never system-wide; can be turned off | later |
| M11 | A Docker image | later |
| M12 | Packages: Arch Linux (also on the AUR) and `.deb` | later |
| - | Several off-site storages at once, such as Nextcloud and Cloudflare R2, each disconnected on its own | later, not placed yet |
| - | A command that uninstalls cblstk, and asks what to do with the servers, backups and settings | later, not placed yet |
| [Relay](docs/relay-plan.md) | Optional: players join a server behind a router without port forwarding, through a relay anyone can host | planned, near 1.0 |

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
