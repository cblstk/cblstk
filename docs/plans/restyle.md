# Restyle - the look of cblstk.dev, a sidebar, and tabs on a server's page

Approved by the maintainer on 2026-12-29, who also made the decisions below.
One branch (`restyle`) and one release, **v0.10.0**.

A new session reads AGENTS.md, design.md and this file, then `git log origin/main..HEAD`, and
carries on from the first commit below that isn't there yet. When a step differs from the plan,
the "As built" section at the end says so, in the same branch.

## Context
Looked at in Chromium on 2026-12-29, with demo servers, in dark at 1280 pixels and in light at 320:
- An admin's page of a server is about 3,700 pixels long, with everything in one column
- Login providers, alerts and off-site backups are linked from the Users page only, and one server from another through
  the start page only
- At 320 pixels almost every page scrolls sideways, mostly because of the header. Tables don't fit either
- In the light theme states and links fail AA as small text (2.1 to 4.46, 4.5 is needed). So do hints, in both themes
- Errors are bare text without a way back. Deleting a backup and removing mods take one click, without a question
- Fonts, styles and scripts are sent without any caching information

No change to the node API, the database, permissions or the CSP, and no new Go or JavaScript dependency. The one new file
from elsewhere is an icon font. AGENTS.md names Alpine.js, but the panel has never contained it: this needs only plain
JavaScript, and AGENTS.md is corrected.

## Decisions (by the maintainer)
**Navigation**
1. **The sidebar** has all servers with their state, "New server", the admin pages, the account, logging out and the
   theme button. The open server unfolds and shows its tabs
2. **On a desktop it collapses** to about 80 pixels, with small text below the icons. Remembered per browser
3. **On a phone** a menu button opens it over the page. The tabs are also above the page there
4. **More than 8 servers:** its list scrolls and gets a filter, and the start page has rows instead of cards

**A server's page**

5. **On every tab:** name, state, Start or Stop, players and memory
6. **Overview** has the status, the graphs and a small console. The Console tab has the same one at full height
7. **Settings** has four parts, each with a URL: Game, Server, Access, Delete. The backup schedule goes to Backups

**Look**

8. **Tighter than cblstk.dev**, in the same style: text of 14 to 15 pixels, less padding
9. **Colors have fixed meanings.** Ember: servers, links, main actions. Iris: admin and account. Foam: running, success.
   Gold: starting, stopping, warnings. Love: crashed, errors, deleting. Grey: stopped, sleeping
10. **Motion:** the state's dot pulses while a server runs, starts or stops, colors fade on hover, and the logo's blocks drop
    into place on the login page. Nothing else moves, and nothing at all with `prefers-reduced-motion`
11. **Theme:** auto, light or dark, auto at first. Kept per browser, as "per user" would need the database. The console is
    always dark
12. **Login** is a box in the middle, below the name and its pronunciation, which leave the start page. **Error pages** stand
    alone, without the sidebar, with a way back
13. **brand.md follows the landing page** where they differ: its light colors, its greys for text, `/ˈkɒb.əl.stæk/`

**Fixes that come along**

14. **What takes something away asks first**, in the page: deleting a backup or a copy, removing mods, cleaning up,
    revoking a role, disabling a user or making them no admin, resetting a password or two-factor login, removing an
    alert target or the storage
15. **Daily use:** a notice when the panel can't be reached, busy buttons, console history, times in the browser's time zone
16. **The rest:** cached static files, one off-site form at a time, a warning about unsaved changes, selecting all mods

Later, with a plan of its own: **v0.10.1** installs several mods at once (see "Not in it").

## Pages: old place -> new place
Roles are as they are today. A tab that a user can't use isn't shown, and its address still answers 403 (404 without a
role on the server), as decided in internal/panel.

| Tab | Address | Who | What is there |
|---|---|---|---|
| Overview | `/servers/{id}` | viewer | software, port, hours this month, folder (admin); graphs; small console; a running or failed install (owner) |
| Console | `/servers/{id}/console` | viewer | the console; the command line for operators |
| Files | `/servers/{id}/files` | owner | as today, with its pages `edit` and `item` |
| Mods | `/servers/{id}/content` | owner | as today: kinds, Modpack, search, project pages, "Update everything" |
| Backups | `/servers/{id}/backups` | operator | list, "Back up now"; owners: restore, delete, schedule, copying off-site |
| Settings: Game | `/servers/{id}/properties` | owner | the `server.properties` form |
| Settings: Server | `/servers/{id}/settings` | owner | name, install again, upgrade, sleep; admins: memory, port, Java |
| Settings: Access | `/servers/{id}/access` | owner | who has which role |
| Settings: Delete | `/servers/{id}/delete` | admin | type the name to delete |

- **The Mods tab** is called Plugins or Data packs where that is what the server mainly takes, as its link is today. A server
  with a jar of its own has none
- **Settings** opens on Game

| Other page | Address | Change |
|---|---|---|
| Servers | `/` | cards or rows, with players, memory and Start or Stop; the notice of a new release and its switch stay |
| New server, from a modpack | `/servers/new`, its modpack pages | boxes; "New server" is current in the sidebar |
| Users | `/admin/users` | the three links to other admin pages move to the sidebar |
| Login providers, Alerts | `/admin/providers`, `/admin/alerts` | one box for each that is set up, then the forms to add one |
| Off-site backups | `/admin/offsite` | `?storage=s3`, `sftp` or `webdav` picks the one form shown; says that a new storage replaces the old |
| Older copies | `/admin/offsite/older` | below Off-site backups |
| Account | `/account` | boxes: password, two-factor login, recovery codes, passkeys, other logins |
| Log in | `/login` | a box in the middle |
| 400, 403, 404, 405, 500 | any | a page instead of bare text |

**Every address of today keeps working:**
- `GET /servers/{id}/console` stays the WebSocket for an upgrade, and is the tab for anything else
- `GET /servers/{id}/backups` stays the block for htmx, and is the tab otherwise, with `Vary: HX-Request`
- `/servers/{id}?upgrade=show` redirects to `/servers/{id}/settings?upgrade=show`
- Forms post to where they do now. What answered with the whole server page answers with the tab the form is on
- `POST /servers/{id}/settings` takes the sleep setting and the schedule from two forms now: a field that is missing stays as
  it is stored, as `edit` does it

**States each page needs:** empty (no servers, backups, files, mods, roles, alerts, storage), a failed lookup (stats,
backups, Modrinth, storage), a running task, the six server states, each role, a problem in a form with the values as
typed, no JavaScript.

## How it looks
- **Tokens** come from cblstk.dev's `style.css`, light and dark in one `light-dark()` pair each. Text uses only those that pass AA
  as small text. The plain Dawn colors and the faint grey are for borders and marks
- **Boxes:** thin, rounded, the title set into the top border. A destructive one has a border in love
- **Buttons:** an icon and text in brackets, `[ Start ]`. A main action's icon is ember, a destructive one's love. On a phone they
  are at least 44 pixels high to tap, elsewhere 24
- **Icons** only with text beside or below them, and hidden from screen readers
- **State:** a dot of its own shape for each state, and always its name
- **Where usability wins over the look:** input fields keep a full border, so that they are seen as fields. Tables stay tables
  on a desktop, without a box per row. The current tab and page have a mark besides their color
- **Phones:** the tables of files, mods, backups, users and roles become one block for each row, with the column's name before
  each value. Long names wrap or are cut with the whole name in `title`
- **Large screens:** the page is at most about 110rem wide, forms about 40rem. The console and lists take the width there is

## How it works
**Layout and sidebar**
- `Layout` gets a view of the sidebar, built in Go for whole pages only: no query for blocks, images or downloads. It uses
  `panel.Servers`, so it lists exactly the servers that the user has a role on. If that fails, the page still shows and
  the sidebar says so
- The states in it are fetched every 5 s from a new `GET /servers/states`, which answers with one small element for each
  server
- The menu on a phone is the same `<nav>`, opened as a popover: that works without JavaScript, closes with Escape and gives the
  focus back
- `theme.js` is loaded in the head without `defer`, and sets the theme and the collapsed sidebar before the first paint. With
  storage blocked, both work until the page is left

**The head of a server's page** is today's state block with players and memory, still fetched every 2 s. Its buttons get
ids: without them, htmx drops the keyboard focus at every refresh.

**Asking first** is a `<details>` with the button as its summary and the real one inside, as on the Login providers page. It
needs no JavaScript, and the server's own confirmations of a restore and a deletion stay. A block that refreshes itself
waits while a question in it is open, or it would close by itself.

**Error pages:** one function in place of `http.Error` and `http.NotFound` in the pages' handlers. It answers with a page
if the request asks for `text/html` and isn't htmx's, and with today's text otherwise. The status doesn't change, a
missing server and one without a role look the same, and causes only go to the log. guard's own two refusals stay text:
a foreign host gets nothing of the panel.

**Times** are sent as UTC in a `<time>`, and a script shows them in the browser's zone, with UTC in `title`. Sentences that name a
backup by its time have it as a part of its own, so that a question and the list never show two times for one backup.

**Console:** one script and one block for both tabs. xterm.js gets its sixteen colors from CSS variables, and the embedded
JetBrains Mono. Arrow up and down go through the commands sent since the page was loaded: nothing is stored.

**Static files:** the font files' names have a number that changes with their content, so they are cached for a year. Styles,
scripts and images get an ETag from their content and are checked at each use, so that an update shows at once.

**The icon font** is a subset of Symbols Nerd Font with only `nf-md-*` and `nf-linux-*`, made with `pyftsubset` from a release
whose version and checksum are written beside it, with its license. Icons have names in one Go file. A test
compares them with the list the subset was made from.

## Commits (test first, `make check` on each)
1. `docs`: this plan; brand.md as decided; design.md and the README roadmap get v0.10.1; AGENTS.md without Alpine.js

**The base**

2. `feat(web)`: static files are cached
3. `feat(web)`: tokens, icon font, text, links, buttons, boxes, forms, tables, notices. Every page has the new basics at once
4. `feat(web)`: the theme button; the console always dark
5. `feat(web)`: the sidebar, its states, the menu on a phone, collapsing
6. `feat(web)`: the tabs with their addresses and the head above them; every section moves to its tab

**The first full page**

7. `feat(web)`: Overview, with the small console

**Stop here:** show it in both themes and on both widths, and wait for the maintainer's OK.

**The other pages**

8. `feat(web)`: Console, with its colors and history
9. `feat(web)`: the start page, cards and rows
10. `feat(web)`: asking first, everywhere in decision 14
11. `feat(web)`: Backups, with the schedule and copying
12. `feat(web)`: the four parts of Settings
13. `feat(web)`: Mods, project pages, updates and Modpack; selecting all
14. `feat(web)`: Files, and the editor with its warning
15. `feat(web)`: New server, also from a modpack
16. `feat(web)`: Users, Login providers and Alerts
17. `feat(web)`: Off-site backups, one form at a time, and Older copies
18. `feat(web)`: Account and Log in
19. `feat(web)`: error pages
20. `feat(web)`: busy buttons and the notice that the panel can't be reached
21. `feat(web)`: times in the browser's zone

**The end**

22. `style(web)`: what no page uses any more goes from the stylesheet
23. `docs`: README with screenshots, the roadmap, CHANGELOG.md, design.md; then the checks; **v0.10.0**

Good places to start a new session: after 1, 7, 12, 18 and 21.

## Tests
- **Tabs:** each address as admin, owner, operator, viewer and without a role: 200, 403 or 404, and the tabs that are linked.
  Every form answers with its own tab, also when it is refused
- **Old addresses:** the WebSocket and the page on `/console`, block and page on `/backups`, the redirect of `?upgrade=show`
- **Settings:** the sleep form leaves the schedule alone and the other way round; a refused value comes back as typed
- **Sidebar:** only the user's own servers; no admin links for others; 0, 1, 8 and 9 servers; a failed lookup
- **Asking first:** each action in decision 14 has its question in the page
- **Errors:** a page for a browser, text for htmx, `fetch` and images; the same answer for a missing server and one without a
  role; no cause in it
- **Static files:** a year for fonts, 304 for an ETag that fits, new content after a change; the font's checksum
- **Looks that can be tested:** the contrast of every pair of text and background token, computed from the stylesheet; no hex
  value and no `style` with a color in a template; every icon beside text and hidden
- **The CSP** is byte for byte today's

**In a browser** (Chromium, driven by a script outside the repository), after commits 7, 18 and 21: every page, dark and
light, at 320, 768, 1280 and 2560 pixels, as admin and as viewer, and the server pages as operator and owner too:
- nothing scrolls sideways; no error in the browser's console; no request to another host
- a server name of 32 characters, 500 files, 30 servers, an empty panel
- all of a daily round by keyboard alone, with visible focus that stays through the refreshes
- without JavaScript: navigation, start and stop, backups, settings, asking first
- reduced motion; the panel stopped while a page is open; a session that has ended
- Firefox for the pages that use popovers, `<details>` and the sidebar

**Before asking to push:** `make check`, crapper and dryer on the changed Go files, mutator only if the maintainer says so,
`/security-review` and `/insecure-defaults:audit` (the handlers' role checks and error answers change), `shellcheck` if a
script changed.
**On the Pi, by the maintainer**, pulled and compiled there: a daily round on a desktop and on a phone, behind the proxy.

## With the release
- README: screenshots of the start page, Overview, Mods and Backups, dark and light, with demo data only
- Reported to the maintainer, not changed here: the pages of the wiki that describe where things are, and on cblstk.dev the
  card "New look" under Planned

## Not in it
- **Several mods at once** (v0.10.1): ticking mods in the search, which stay ticked while searching on, then one list with
  what they need and what conflicts, then installing all. It needs a method in internal/panel. Real progress, such as "3 of
  12 files", also needs a change to the node API, which that plan proposes. Until then a page says only that it is downloading
- A theme per user, a Restart button, a filter for files, other languages
- Several storages at once: the page only says more clearly that there is one
- Redirects after a form was sent: reloading such a page still asks to send it again, as today
- Any change to cblstk.dev or the wiki

## As built
Commits 1 to 12:
- **Fonts** end in the first 8 digits of their SHA-256, not in a number that is counted up: a test compares them, so that a
  changed font can't keep its name. `make icons` cuts the icon font to the list in `web/static/fonts/symbols.txt`
- **Icons** are on every button since commit 3, not page by page
- **Lists** become blocks where the page has less than 40rem of room, not only on a phone: beside the sidebar a small window
  has as little
- **The menu** takes the sidebar's place below 48rem. Folded, the sidebar is 5.5rem wide
- **The pulse** takes a second, as the state is replaced every 2 or 5 s and would start it over in the middle otherwise
- **The console looks as on cblstk.dev.** Decided on 2026-12-30: one dark box, with a bar on top that has the server's name,
  its state, players, memory, Start and Stop. On Overview and Console these are only there, not beside the page's title, and
  on Overview the console comes first, so that they are seen without scrolling. The line for commands is the box's last one,
  after a `>` and without a border of its own: the whole box has an ember border while one types in it. A sent command is
  shown in the log, only to who sent it and until the page is left. The time of each line is dimmed, and the line that says
  the server is up is foam
- **On a phone** the tabs come right below the server's name, and the state below them where it isn't on a console's bar: so
  the tabs are at the same place on every tab. Decided on 2026-12-30
- **Memory** is on Overview twice: what the server may use, and what it uses, which is also in the head
- **An install on Overview** is asked for at `/servers/{id}/install?on=overview`, and is hidden unless it runs or failed. The
  button to install again without a reason stays in the settings
- **A stopped server's console** says "Not running.", by the state on its bar, and connects by itself once the server starts
- **The console's sixteen colors** come from fewer tokens: green and blue are both foam, cyan is ember. A color that a server
  picks itself is made lighter if it couldn't be read
- **The start page** asks for its list every 5 s at `GET /servers/list`. Start and Stop are both there, one of them dimmed, as
  on a server's page: with one button that changes, a second press would stop what the first one started. They post to
  `/servers/{id}/start?on=list`, which answers with the list. Why an action failed is said above the list until the next one
- **Asking first:** the button that opened a question says "Cancel" while it is open, and one question is open at a time.
  Removing a login provider and deleting one of the older copies ask the same way. `panel.js` holds a block back while a
  question in it is open, and lets it catch up afterwards
- **Backups:** the list takes the width there is, with Schedule and Off-site copies in boxes of their own below it. What a
  change did is said in the box it was made in; a backup or restore that began is said once, by the line about the task.
  Every button in the list has an id, so a refresh gives it the focus back. The question before a restore takes the focus,
  as the list can be long
- **Settings** has a box for each thing that is changed on its own: Server has Name, Sleep, Software (what is installed, with
  Install again and Upgrade) and, for admins, Machine. Each box says what its own form did. A role that couldn't be given
  comes back as typed. The fields of Game are beside each other where there is room
