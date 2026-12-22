# cblstk relay - plan

Status: a plan. Nothing here is built, and work starts late, near version 0.9 or 1.0. Facts were
checked on 2026-12-23; what could not be checked is marked **(not verified)**. Versions, prices, mods
and Azure's offer must be checked again before R1.

## Summary
A server owner who can't forward a port gets an address like `steve.play.cblstk.dev`. Players
type it into Minecraft Java and join. A small program on a public machine, `cblstk relay`, reads
the name from the first packet and passes the bytes to the owner's cblstk, which has dialled out
to it.

- One TLS control connection per server, plus one TLS connection per player, all to port 443
- Standard library only, if the relay has a key of its own (decision 6)
- No IP address is written down anywhere by the relay
- Our own code, about the size of the sleeper and its tests; mc-router and mineshare are read for
	ideas, not copied
- Six small milestones, R1 to R6. R1 lets one friend join one test server

### Scope
- Java Edition over TCP, one wildcard DNS record, names made by the relay's admin
- A relay anyone can host with their own domain, on any Linux machine

### Non-goals
- Bedrock, voice chat mods and anything else over UDP; SRV records; custom domains per server
- Public sign-up, payments, several relays that share names, hiding from a large DDoS
- Hiding player traffic from the relay's operator (see Privacy)

## Where the repo differs from the task
I followed the repo in each case.

- There is no `cblstk serve`: the daemon is `cblstk all`
- Settings are flags, with an env file for the systemd unit, not a config file. The relay does the
	same
- There is no Docker image yet: it is milestone M9. The relay's image waits for it
- Sleep and wake live in the node (`internal/node`, `internal/mcproto`), not in the panel. The
	agent belongs there too: the panel never touches connections
- "A node keeps no server configuration of its own" (`internal/nodeapi/api.go`), so the relay's
	settings live in the panel's database and are handed to the node. That needs a migration and a
	node API change, which need your yes (R4)
- The relay is on no roadmap. Milestone plans live in `docs/plans/`; each R milestone gets its own
	short plan there when it starts

## Architecture

```
	player (Minecraft Java)
		|  TCP 25565, plain Minecraft protocol
		v
	*.play.example.org  --DNS only-->  relay machine
		+----------------------------------------------+
		| cblstk relay                                 |
		|   :25565 players    read name, find agent    |
		|   :443   agents     TLS 1.3, tokens          |
		|   127.0.0.1:9464    health and metrics       |
		|   relay.db          names, hashes, traffic   |
		+----------------------------------------------+
		^                          ^
		|  control connection      |  one connection per player
		|  (one per server)        |  (dialled by the agent when asked)
		|                          |
	+----------------------------------------------+
	| cblstk all, on the owner's machine           |
	|   node: relay agent                          |
	|     -> 127.0.0.1:<the server's port>         |
	|        the Minecraft server, or the sleeper  |
	+----------------------------------------------+
```

One join, step by step:

1. The player connects and sends the handshake. The relay reads that one packet and no more
2. The relay finds the name's control connection and sends `open` with a one-time ticket
3. The agent dials `127.0.0.1:<port>`. If that fails it answers `refuse` on the control connection
4. The agent dials the relay on 443 and sends `join` with the ticket
5. The relay sends the handshake bytes it had read, then copies bytes both ways until one side ends

Packages:

- `internal/relay`: the relay: listeners, names, limits, accounting
- `internal/relayproto`: the messages between relay and agent, shared by both
- `internal/relayagent`: the agent. It gets a "dial this server" function from the node
- `internal/mcproto`: gains a public handshake parser and the "answer this player and close" code,
	taken out of the sleeper so that both use it

## Decisions

**1. Write our own.**
- Alternatives: embed [mc-router](https://github.com/itzg/mc-router) (MIT, Go, active), or use
	[mineshare](https://github.com/gabeperson/mineshare) (Apache-2.0, Rust)
- mc-router dials its backends, so it needs a route to them; its only tunnel is ngrok. Its module
	pulls in the Docker and Kubernetes clients. It is a program more than a library
- mineshare is the same idea as this plan and shows that it works, but it is Rust, uses three
	ports, and its README names Minecraft 1.8 to 1.21
- Taken as ideas: from mc-router, cutting the address at the first NUL, lower case, one trailing
	dot; from mineshare, one connection per player with a one-time ID
- Licences: both could go into an AGPL-3.0 project if their notices were kept
	([GNU's list](https://www.gnu.org/licenses/license-list.en.html) calls Apache-2.0 compatible
	with GPLv3; MIT is permissive). We copy no code, so nothing is owed

**2. One connection per player, not one multiplexed connection.** See Tunnel.

**3. TCP and TLS, not QUIC.** QUIC has no head-of-line blocking between streams, but it needs
[quic-go](https://github.com/quic-go/quic-go) (MIT, v0.67.0) and UDP, which some networks block.
One TCP connection per player gives the same separation with the standard library.

**4. One token per name.** Alternative: an agent identity that owns many names, or client
certificates. A cblstk with three relayed servers simply keeps three control connections; there is
no agent record to manage, and revoking a name can't touch another one.

**5. The relay keeps its state in SQLite.** Alternative: a JSON file. We already ship SQLite, and
the CLI and the running relay can both use the file safely.

**6. How an agent knows it reached the real relay - still open.** Only agents use TLS here, never
players or browsers, so a public certificate is not required.
- **A. The relay's own key, pinned (recommended).** At its first start the relay makes a key. The text
	the admin hands over holds the token and the key's fingerprint, and the agent accepts that key only
	- plus: standard library only, nothing to renew, no third party, no public record of the host name,
		works without waiting for DNS; stricter than a public certificate, which any authority could issue
	- minus: if the key is lost or stolen, every owner needs a new token text
	- minus: Go needs `InsecureSkipVerify` with our own check beside it. Reviews will flag it, so tests
		must prove that a wrong key is refused. A small trial of this passed
- **B. [autocert](https://pkg.go.dev/golang.org/x/crypto/acme/autocert).** Let's Encrypt certificates
	from inside the relay, renewed by itself, on port 443 only. In `x/crypto`, which we use already;
	brings in `golang.org/x/text`. Depends on Let's Encrypt, and the host name becomes public
- **C. A certificate from outside**, by certbot, lego or acme.sh, given with `-tls-cert` and
	`-tls-key`. No code for issuing, but one more program to install and renew, and the relay must
	reload the files. Suits people who have certificates already
- **D. Our own ACME client** on [x/crypto/acme](https://pkg.go.dev/golang.org/x/crypto/acme). Avoids
	`x/text`, but it is security code to maintain for no other gain. Not recommended

The rest of this plan holds for any of them.

## 1. Routing

### Reading the name
- The handshake is packet 0x00: protocol version, address (at most 255 characters), port, intent
	([protocol](https://minecraft.wiki/w/Java_Edition_protocol/Packets#Handshake))
- `mcproto.ReadPacket` already reads across split TCP segments and takes nothing past the packet, so
	the relay can keep the exact bytes and send them on unchanged
- Limits: 512 bytes for the packet (as the sleeper has), 5 seconds from connect to a full handshake
- Clean-up, only for finding the name; the bytes passed on keep the original:
	1. cut at the first NUL: Forge clients add a marker such as `\0FML3\0`. mc-router does the same
		([source](https://github.com/itzg/mc-router/blob/master/server/routes.go)). Cutting at the NUL
		covers markers we don't know
	2. remove one trailing dot
	3. ASCII lower case
	4. require exactly `<name>.<domain>`, with a valid name (see Identity). Anything else is unknown
- Intents: 1 is a status ping, 2 a login, 3 a transfer from another server. 2 and 3 are both logins
	here. Whether transfers are accepted stays the server's choice (`accepts-transfers`, off by
	default). Any other intent is closed
- An SRV record would change nothing: since 1.17.1 the client puts the resolved name in the packet
	for a login, but a ping keeps the typed one. One more reason not to use SRV

### Legacy pings
- Clients before 1.7 open with byte 0xFE. The relay closes them without an answer, as the sleeper
	does. Modern clients also try this after a failed ping, so it will be seen often and is not logged
- 0xFE could also start a modern packet of 254, 382 or 510 bytes. A handshake for one of our names is
	never that long, so the first byte is enough

### What players see
- Unknown name: in the server list "No server has this address"; on joining, the same text
- Known name, agent not connected: "This server's host is offline"
- Agent connected, server stopped: "This server is stopped"
- Sleeping: the sleeper's own answers, through the tunnel (see Sleep)
- Relay full, name full or over its monthly cap: "This server can't take more players right now"
- Too many connections from one IP: closed with no answer

Names are not secrets: telling "unknown" from "offline" helps a player who mistyped, and a server
that must stay private needs a whitelist anyway.

## 2. Tunnel

### One connection for all, or one per player
Multiplexed ([yamux](https://github.com/hashicorp/yamux), MPL-2.0, v0.1.2):
- plus: joining costs half a round trip, one socket per server
- minus: a lost packet stops every player until it is resent (head-of-line blocking,
	[explained here](https://http3-explained.haxx.se/en/why-quic/why-tcphol)), and one player loading
	chunks delays the others' small packets
- minus: needs its own flow control per stream, so a dependency or tricky code
- minus: when the connection drops, every player drops

One per player:
- plus: loss, slow players and closing stay with one player; TCP does the backpressure
- plus: standard library only, and little code
- plus: players stay on when only the control connection drops
- minus: a join takes about 3 more round trips between agent and relay (open, TCP, TLS 1.3, join).
	That is 90 ms on a 30 ms path, once per join or ping, and nothing after that
- minus: more sockets and TLS handshakes on the relay

**Recommendation: one per player.** The cost falls on the join, where nobody notices it; the gain is
during play. If list pings turn out too expensive, caching each name's status for a few seconds
comes before any multiplexing.

### Protocol
- TLS 1.3 only. The version is the ALPN name, `cblstk-relay/1`. A client that offers no ALPN is
	closed, since Go lets that through
- Messages before the raw bytes start: a 2-byte length and a JSON object, at most 4 KB. Unknown
	fields are ignored, unknown types close the connection
- `hello` (agent: token, cblstk version), `welcome` (relay: address, limits), `open` (relay: ticket,
	login or status, the player's address if asked for), `refuse` (agent: ticket, reason), `join` (agent: ticket, on a
	new connection), `ping`/`pong` (with this month's traffic), `bye` (relay: reason)
- `open` has no field for a target address, so a relay can't even ask for one. The player's own address
	is in it only when the agent's `hello` asked for it, for PROXY protocol
- A ticket is 128 random bits, works once, for 10 seconds, and only for the name it was made for
- A breaking change makes `cblstk-relay/2`. A relay speaks the current and the previous version;
	upgrade the relay first

### Staying connected
- The relay pings each control connection every 20 seconds and drops it after 60 without an answer.
	That is well below Azure's 4-minute idle timeout for inbound flows
	([docs](https://learn.microsoft.com/en-us/azure/virtual-network/ip-services/public-ip-addresses))
- Player connections need no pings: Minecraft sends a keep alive at least every 15 seconds
	([FAQ](https://minecraft.wiki/w/Java_Edition_protocol/FAQ)). A connection with no bytes for 2
	minutes, or a write stuck for 30 seconds, is closed
- Reconnect after 1 second, doubling to 60, each wait random between half and all of it, so agents
	don't return all at once. A connection that held for a minute resets it
- `bye` with "bad token" or "revoked" stops the retries until the settings change or cblstk restarts

### Backpressure
Each direction is a plain copy with one fixed buffer. A slow player fills their own TCP window, which
stops the read from the server. Nothing queues in memory. When one side finishes sending, that is
passed on (`CloseWrite`), so a final "disconnected" message still arrives.

### Duplicates and restarts
- **Two agents with one token:** the newest wins. After a network change the relay may still hold the
	dead connection, and the owner should not wait for it. The older agent gets `bye: replaced`, waits
	5 minutes before it tries again, and shows it in the panel, so two copies don't fight
- **The relay restarts:** every relayed player drops; agents are back within seconds
- **cblstk restarts:** relayed players drop too, though the Minecraft server keeps running and
	players who joined directly stay on. The docs must say so, since an update restarts cblstk

## 3. Identity

- On the relay, the admin runs `cblstk relay name add steve`. It prints the address and a token,
	once. The admin gives the token to the server's owner, who puts it into the panel
- The token is `auth.NewToken()`: 32 random bytes. The relay stores only its SHA-256
	(`auth.HashToken`), like session tokens. cblstk must keep the token itself, in the panel's
	database, which only the `cblstk` user can read; it is never shown again nor logged
- **Rotate:** `cblstk relay name rotate steve` prints a new token; the old one stops working at once
- **Revoke:** `name disable` keeps the name, `name remove` deletes it. A running relay checks each
	live token again with every ping, so a revoked agent is cut within 20 seconds, players included
- A removed name is remembered; giving it to someone else needs `-reuse`, so nobody gets another
	server's old players by accident
- A token sent over a chat should be rotated if that chat is not trusted. A one-time enrolment code
	would avoid that; it is more code and more states, so not in v1

### Name rules
- 3 to 32 characters: `a-z`, `0-9` and `-`; starts with a letter, no `-` at the end, no `--` (which
	also excludes `xn--` names that imitate others)
- Exactly one label: `a.b.play.example.org` is unknown
- Reserved, in the code: `relay` (its own host name), `www`, `mail`, `api`, `admin`, `panel`,
	`status`, `support`, `help`, `mc`, `play`, `cblstk`, `minecraft`, `mojang`, `ns1` to `ns4`,
	`localhost`, `autoconfig`, `autodiscover`, `wpad`. `-reserve` adds more

## 4. Security

### Players (anyone on the internet)
- Slow or broken handshakes: 5 seconds, 512 bytes, at most 256 unfinished handshakes at once
- Floods: per IPv4 address or IPv6 /64, 20 new connections per 10 seconds and 30 open at once.
	Generous, since players behind CGNAT share an address. All numbers are flags' defaults to be
	checked by the load test. These counts live in memory only and are forgotten a minute after an
	address's last connection
- Per name: 50 connections at once and a bandwidth limit (default 20 Mbit/s, a small token bucket of
	our own). Per relay: 1000 connections
- A flood that fills the machine's line can't be stopped by the program. What Azure does by default
	against that: **(not verified)**
- The relay makes a private server public. A whitelist is advised, and close to required for
	offline-mode servers, where anybody can use any player's name

### Agents (hold a token, may be hostile)
- The name comes from the token, never from a message, so an agent can't take another's name or
	tickets
- The same connection limits per IP, plus the per-name limits. A hostile agent can waste traffic up
	to its cap; the admin disables it
- A stolen token lets someone answer as that server. The real agent then sees "replaced" in its panel

### The relay (its operator may be hostile, or it is broken into)
- The agent connects only to `127.0.0.1:<port>` of the server the token belongs to, looked up in the
	node. Nothing the relay sends chooses it
- So the worst a relay can do is what any player can: speak Minecraft to that one server. It can also
	read and change traffic that Minecraft does not encrypt (see Privacy), and lie about player
	addresses if PROXY protocol is on
- The agent caps open player connections (50) and bounds every message, so a relay can't exhaust the
	owner's machine
- The relay's identity is always checked; there is no flag to skip it

### Running it
- A systemd unit with its own user, `cblstk-relay`: only `CAP_NET_BIND_SERVICE` (for 443), no new
	privileges, read-only system, one state directory, `MemoryMax=512M`, `LimitNOFILE=8192`. No polkit
	rule and nothing as root. It shares nothing with the `cblstk` user
- R1 touches authentication and the network, so it needs the security review and the
	insecure-defaults audit, as does every later milestone

## 5. Privacy
- **Online mode:** the player and the server set up encryption that the relay can't read. The
	machine still handles IP addresses, times, amounts, and the player's name, which is sent before
	encryption starts. Our relay keeps none of them, but a changed one could
- **Offline mode:** nothing is encrypted between player and server
	([wiki](https://minecraft.wiki/w/Java_Edition_protocol/Encryption): "offline mode is now
	unencrypted"). The operator could read chat and commands, including an EasyAuth `/login` password.
	Since 1.20.5 the protocol allows encryption in offline mode again; that the vanilla server never
	uses it is **(not verified)**. A mod, [OfflineEncryptor](https://modrinth.com/mod/offlineencryptor),
	does; it stops reading, but not an operator who actively sits in the middle
- Also true without any relay: the player's own network and provider can read the same traffic. The
	TLS here only covers the agent-to-relay half

### Warning people
- The panel shows this next to the switch, and asks for a tick before enabling:
	"Players' traffic passes through <relay host>. If your server runs in offline mode, whoever runs
	that relay can read everything, including passwords typed into the chat. Use one you trust, and
	tell your players not to reuse a password"
- cblstk can't read `online-mode` (it can't open a server's files), so the warning always shows. M6
	may make it exact
- The README says the same, for owners and for players

### What the relay keeps
- **No IP addresses.** Not in the log, the database, the metrics or `relay status`; not of players, nor
	of agents. They are in memory only: while a connection is open, and up to a minute longer for the
	limits per address
- No player names, no payload, no tokens, and no line per connection. None of this can be switched on,
	at any log level
- The log has: start and stop, agents coming and going (by server name), errors, and once an hour how
	many connections were refused and why. systemd's usual log retention applies
- The database has bytes per server name, for this month and the last one, for the caps
- A trap to test for: Go's network errors contain both addresses in their text, so they must never be
	logged as they are. An end-to-end test searches everything the relay wrote for the test client's
	address
- The price: after an attack there is no record of who it was, and the admin can't block one address by
	hand. The automatic limits are the only answer. I think that is right for a private relay
- What we can't change: the hosting provider and DNS resolvers see addresses. On Azure, leave flow logs
	off
- A server's owner sees addresses only by turning PROXY protocol on, and the Minecraft server then
	writes them to its own log, as with a forwarded port. The panel says so next to the switch

## 6. Real player addresses

### Without PROXY protocol (the default)
The server sees every relayed player as 127.0.0.1:
- `ban-ip` on one relayed player bans all of them. Ban by name, or use the whitelist
- **Auth mods that log a player in again by IP are dangerous:** with one address for all, a stranger
	who takes a player's name can skip the password. EasyAuth's sessions work like that (24 hours by
	default). Its current source refuses them on loopback by default
	([`disableSessionForLoopback`](https://github.com/NikitaCartes/EasyAuth/blob/stonecutter/src/main/java/xyz/nikitacartes/easyauth/config/ExtendedConfigV1.java));
	older versions may not. The warning in the panel and the README names this
- `prevent-proxy-connections=true` compares the address with the one Mojang saw and would probably
	kick relayed players **(not verified; test in R1)**
- Limits per IP in plugins or mods count all relayed players together

### With PROXY protocol v2 (a switch per server, off by default)
- The agent sends the [v2 header](https://www.haproxy.org/download/2.4/doc/proxy-protocol.txt) with
	the address from `open` before the player's bytes. The encoder is about 30 lines, so no library
- Turn it on only for a relay you trust: a hostile one could then invent addresses, get around IP
	bans, and use an EasyAuth session
- Both ends must agree: a server that does not expect the header can't be joined

### Fabric support (checked on Modrinth)
**No mod lists 26.4, the current release (26.4.1).** The newest version listed is 26.3:
- [Proxy Protocol Support](https://github.com/PanSzelescik/proxy-protocol-support), MIT, the most
	used: 26.1 to 26.3. By default it accepts 127.0.0.1 both with and without a header, so the node's
	own ping still works. Recommended
- HAProxyCompat, GPL-3.0-or-later: 26.1.2 to 26.3
- PROXY protocol Wrapper, GPL-3.0-or-later: 1.21.11 and 26.3
- ProperProxyProtocol, all rights reserved: up to 1.21.11

Paper has it built in
([`proxies.proxy-protocol`](https://docs.papermc.io/paper/reference/global-configuration/)). The node
pings each server on 127.0.0.1 every 10 seconds to count players. If Paper then refuses connections
without a header, the count is lost and the server never sleeps. The fix is for that ping to send
a header of type LOCAL, made for health checks **(Paper's behaviour not verified; test in R2)**.

## 7. Sleep and wake
Nearly free, because the agent connects to the server's port and a sleeping server's port is held by
the sleeper (`internal/mcproto/sleeper.go`):
- A ping gets "Sleeping - join to wake it up" and never wakes anything
- A login attempt starts the server and tells the player to join again in a minute
- The agent has no wake logic, and there is still one place that decides

What needs care:
- The control connection stays up while a server sleeps or is stopped
- With PROXY protocol on, the sleeper must not get the header. The node knows whether it holds the
	port, so it leaves the header out then
- The sleeper takes 32 connections at once and closes the rest. Relayed pings share that limit with
	direct ones; the relay's limits per IP come first
- A bot that sends a real login still wakes a server, as on a direct port. It is less likely here:
	scanners try addresses, and without the name they reach nothing. Names appear in
	no public certificate. If it happens anyway, the next step is a
	limit on wakes per hour, in the sleeper, for direct players too

## 8. Panel
- A "Relay" card on the server's page, in templ and htmx, refreshed like the stats card
	- status in words and an icon: off, connecting, connected, replaced by another agent, token
		refused, over the monthly cap
	- the address with a copy button (Alpine.js), and this month's traffic with the cap
	- for owners: a field for the token (write-only), the PROXY protocol switch, enable, disable
- Rights, decided in `internal/panel`: a **viewer** sees address and status; an **operator** also sees
	traffic; an **owner** changes settings; an admin does everything. No role gives 404, too weak a
	role 403, as everywhere
- Which relay to use is a flag on the daemon, `-relay relay.play.example.org:443`, empty by default.
	Without it the card is not shown. So an owner can't make cblstk connect to a host of their choice
- Data: one table, `server_relays` (server, token, enabled, PROXY protocol). Deleting a server deletes
	its row
- Node API: `SetRelays(ctx, []Relay)` hands over the whole wanted list, at startup and after each
	change, so calling it twice changes nothing; `RelayStatus(ctx, id)` reads the state
- Enabling, disabling and changing a token go to the audit log, without the token

## 9. Operations

### Settings
- Flags of `cblstk relay`, set in the unit from `/etc/cblstk-relay/relay.env`:

```
	cblstk relay \
		-domain play.example.org \
		-data /var/lib/cblstk-relay \
		-players :25565 -agents :443 \
		-metrics 127.0.0.1:9464 \
		-monthly-cap-gb 80
```

- Names are data, not settings: `cblstk relay name add|list|rotate|disable|remove`, run as the
	`cblstk-relay` user on the relay machine

### DNS
- One record, `*.play` A `<address>`, TTL 5 minutes, **DNS only**. Cloudflare allows such wildcards
	unproxied and only as the first label
	([docs](https://developers.cloudflare.com/dns/manage-dns-records/reference/wildcard-dns-records/));
	`*.play` fits. A proxied record would not carry Minecraft
- The relay's own name, `relay.play.<domain>`, is covered by the same record
- An explicit record under `play` overrides the wildcard for that name

### Certificates
- With option A of decision 6: none to renew. The key is in the data directory and moves with it
- With option B: one certificate, for `relay.<domain>` only, by the TLS-ALPN-01 challenge on 443
	([Let's Encrypt](https://letsencrypt.org/docs/challenge-types/)), so no DNS token on the relay.
	Lifetimes go down to 45 days on 2028-02-16
	([Let's Encrypt](https://letsencrypt.org/2025/12/02/from-90-to-45)); autocert renews at one third
	left, which fits their advice. Metrics then show the days left, and the health check fails below 7

### Health, metrics, traffic
- On loopback only: `/healthz`, and `/metrics` in Prometheus' text format, written by hand: agents,
	players, bytes per name, refused connections by reason. Counts only
- `cblstk relay status` prints the same for people
- Traffic counts every byte the relay sends, to players and to agents, since that is what Azure
	bills; TCP/IP overhead comes on top, so the cap is set below the free 100 GB. Written to the
	database once a minute: a crash loses at most that
- A cap for the relay and one per name, per calendar month (UTC). At 100% new players are refused, at
	110% the rest are cut. With no cap set, the relay says so in its log at startup

### Upgrades, backup, moving
- Upgrade: replace the binary, restart. Players drop; do it when few are on
- Backup: the data directory. It holds token hashes and the relay's private key, so a copy is kept like
	a password
- Move to another host: install there, copy `/etc/cblstk-relay` and `/var/lib/cblstk-relay` with the
	old relay stopped, start, change the A record. Agents and players follow DNS; no one changes a
	setting

### Firewall
- In: TCP 443 and 25565 from anywhere; SSH from your address only
- Out: system updates and DNS; 443 to Let's Encrypt with option B only
- The owner's machine needs no open port, only outbound 443

## 10. Azure

Prices are Linux pay-as-you-go in USD from
[Azure's price API](https://learn.microsoft.com/en-us/rest/api/cost-management/retail-prices/azure-retail-prices).

- **The offer:** $100 credit for 12 months without a credit card, renewed each year you are a student
	([docs](https://learn.microsoft.com/en-us/azure/education-hub/about-azure-for-students)). When the
	credit is used up the subscription is disabled, so the relay stops but no bill comes
	([offer](https://azure.microsoft.com/en-us/pricing/offers/ms-azr-0170p/))
- **VM: Standard_B2ats v2** (AMD, 2 vCPU, 1 GB, 20% baseline with burst credits,
	[specs](https://learn.microsoft.com/en-us/azure/virtual-machines/sizes/general-purpose/basv2-series)).
	750 hours a month are free for 12 months
	([students](https://azure.microsoft.com/en-us/free/students)); after that about $7.90 a month in
	Italy North or West Europe. The ARM twin, B2pts v2, works too: we build for both
- **Not B1s:** also free, but it retires on 2028-11-15
	([list](https://learn.microsoft.com/en-us/azure/virtual-machines/sizes/retirement/retired-sizes-list))
- **Address:** a Standard static IPv4, $0.005 an hour, about $3.65 a month. Basic ones are gone since
	2025-09-30. I found no free allowance for it
- **Disk:** Standard SSD 32 GB, $2.40 a month. I found no free disk in the student offer
- **Total:** about $6 a month while the VM is free, so about $73 of the $100 a year. Without the free
	VM about $14 a month, so the credit lasts 7 months. Whether the free hours renew with the
	subscription: **(not verified)**
- **Traffic:** in is free; out is free for the first 100 GB a month, then $0.087 a GB
	([prices](https://azure.microsoft.com/en-us/pricing/details/bandwidth/)). If a player used 100
	kbit/s, 100 GB would be about 2,200 player hours; that rate is a guess, and R1 measures it
- **Budget alerts only send mail:** nothing is stopped, and costs arrive 8 to 24 hours late
	([docs](https://learn.microsoft.com/en-us/azure/cost-management-billing/costs/tutorial-acm-create-budgets)).
	The relay's own monthly cap is the real limit
- **Regions:** student subscriptions may only use some, and the list differs per account, by users'
	reports
	([example](https://learn.microsoft.com/en-us/answers/questions/5826596/my-subscription-is-restricted-to-certain-regions-i)).
	Italy North is the best guess for latency; whether yours allows it: **(not verified)**

### What you do by hand
1. Portal, Policy, Assignments: read the allowed regions; pick the nearest with B2ats v2
2. Create the VM: Debian 13, B2ats v2, 32 GB Standard SSD, SSH key only
3. Give it a Standard static public IPv4. It is closed until a network security group opens it: allow
	443 and 25565, and SSH from your address
4. Cost Management: a budget of $10 a month, mail at 50%, 80% and 100%
5. Cloudflare: the `*.play` A record, DNS only
6. On the VM: automatic security updates, then the relay's install steps

## 11. Tests
- **Unit, table-driven:** name clean-up (case, dots, NUL markers, wrong domain, extra labels), name
	rules, reserved names, tickets (once, expired, another name's), limits and caps with a fake clock,
	PROXY v2 bytes against the spec's layout, roles for each panel method
- **Fuzzing** with `go test -fuzz`: the handshake parser, the name clean-up and the message decoder.
	They must never panic, read past the packet or allocate more than the limit. Seeds go in the repo,
	so each `make check` runs them; a longer run comes before each release
- **End to end, in one test process on loopback:** a real relay and agent with a test certificate, a
	fake client and a fake server. Handshakes sent one byte at a time, ping, login, transfer, unknown
	name, stopped server, bytes identical both ways, half close, wrong token, revoked token, duplicate
	agent, relay restart, a wrong relay key, a relay that asks for more than it may, no address in
	anything the relay wrote, and the real sleeper behind an agent:
	100 pings leave it asleep, one login wakes it
- **Load, by hand:** `go test` with a flag, on the VM: 50 players at 250 kbit/s for 10 minutes, one of
	them reading very slowly. Pass: under 256 MB of memory, no other player delayed by the slow one,
	CPU under the VM's 20% baseline
- **For real, with one friend:** see R1

## Milestones
Each gets a short plan in `docs/plans/`, tests first, `make check` for each commit, and the branch
checks before it is sent.

### R1 - One friend joins one server
- `cblstk relay` with TLS, routing, tickets, `name add`, `list` and `remove`, the fixed limits above
	except bandwidth and caps, the rule that no address is written down, and its systemd unit
- The agent in `cblstk all`, for one server, set by flags: `-relay`, `-relay-server <id>`,
	`-relay-token-file`. The last two are temporary and go away in R4
- No panel, no metrics, no PROXY protocol, installed by hand

Accepted when:
- the end-to-end tests pass, and the fuzz targets run 10 minutes each without a finding
- a friend on another network types the name, joins an online-mode test server and plays 30 minutes
	without a disconnect; we note the ping with and without the relay, and the traffic per hour
- on an offline-mode test server with EasyAuth, in the version your friends use, a second player who
	takes the friend's name within the session time is still asked for the password. If not, relaying
	such servers waits for R2, and the warning says so
- the sleeping server shows as sleeping, survives pings and wakes on the friend's join
- `name remove` cuts the friend off within 20 seconds; pulling the agent's network for a minute heals
	without a restart
- the friend's address is nowhere in the relay's log or data directory

### R2 - Real addresses
- PROXY protocol v2, by a temporary flag until the panel has its switch; the sleeper gets no header;
	the node's ping still counts players

Accepted when: a Fabric server with the mod and a Paper server both log the friend's real address,
`ban-ip` stops only the friend, EasyAuth's sessions tell two players apart, and both servers still go
to sleep. Needs a mod for the Minecraft version in use.

### R3 - Safe to leave running
- Bandwidth limit, traffic accounting, monthly caps, `name rotate` and `disable`, health, metrics,
	`relay status`

Accepted when: the load test passes on the VM; a cap of 1 GB stops new players at 1 GB and the rest at
1.1 GB; our count is within 10% of Azure's for one day; a week online without a restart.

### R4 - In the panel
- The migration, the node API, the card, the warnings, the PROXY protocol switch, several servers at
	once; the temporary flags go

Accepted when: an owner connects a server using only the browser and a token; each role sees and may do
exactly what section 8 says, proven by tests; a restart of cblstk reconnects every enabled server.

### R5 - Others can host it
- `deploy/install-relay.sh` with an update path, a self-hosting guide that names no provider, and a
	guide for moving hosts

Accepted when: a fresh Debian machine with another domain works by following only the guide, and a move
to a second machine needs only the copy and the DNS change.

### R6 - Docker image
- The relay in the image M9 brings, tested with the same end-to-end steps

## Prerequisites
Before R1:
- M5 to M9 done. The relay itself needs only M5's remaining Pi checks (a server known to run on real
	Java) and the sleeper, there since M4; the rest is the order you chose
- By hand: the VM, the DNS record, an online-mode and an offline-mode test server with a whitelist, one
	friend
- This plan's facts checked again, above all the PROXY protocol mods and Azure's offer

## Risks
- **Player traffic is readable in offline mode.** Can only be explained, not fixed
- **Older auth mods that trust the IP** (see section 6). The warning comes before the switch
- **One machine:** when the relay is down, every relayed server is unreachable
- **Azure's student offer** can change or end, and its terms may not like a relay for others
	**(not verified: read them before inviting more than friends)**
- **Burst credits:** the VM has 20% of its CPU for good. Many TLS handshakes could use the credits up;
	the load test shows it
- **Abuse:** a public name can be used for scams. With names made by hand the admin knows each owner.
	A public service needs a domain of its own, sign-up, reports and terms: another plan
- **Latency:** every packet makes a detour through the relay. The region decides it

## Decided by you on 2026-12-23
- The relay starts near version 0.9 or 1.0, after M9
- A server's owner enables the relay and enters the token; the admin chooses the relay with the flag
- The relay writes down no IP addresses
- PROXY protocol comes right after R1, and R1 tests EasyAuth

## Open questions
1. Which option of decision 6: the relay's own pinned key (recommended), autocert, or a certificate
	from outside?
2. For later: which regions does your Azure subscription allow? Only the portal shows it
