# Restyle - the look of cblstk.dev, a tree of servers, and tabs on a server's page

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

No change to the node API, the database, permissions or the CSP, and no new Go or JavaScript dependency but Ace (14a). The one new file
from elsewhere is an icon font. AGENTS.md names Alpine.js, but the panel has never contained it: this needs only plain
JavaScript, and AGENTS.md is corrected.

## Decisions (by the maintainer)
**Navigation.** Decided anew on 2026-12-30, after commit 12, in the style of Neovim: a tree as in neo-tree, a status line, and
a server list as in Telescope. Before, it was a sidebar that folded to 80 pixels, with a bar on top on a phone; commits
5 to 12 were built with that. "The navigation" below has the details. More keys, vim's keys in the file editor and another
look of the line were decided later that day, after commit 12g: "More keys" below

1. **The tree** on the left has every server with its state, "new server", the admin pages, and the account with the theme and
   logging out. Servers, admin and account are folders; a server's folder has its tabs, and the current one is unfolded
2. **The status line** at the bottom has cblstk, the current server, "hide tree", how many servers run, and the user.
   With the tree hidden, the tabs are above the page. Remembered per browser
3. **On a phone** the line has cblstk, the current server and Menu, which opens the tree over the page. There is no bar on
   top, and the tabs are always above the page
4. **The server list** opens above the line, from the current server's name or by a key, and has a filter. With more than
   8 servers the start page has rows instead of cards

**Names.** Decided on 2027-01-01. Above and below are the old ones; the addresses stay. In the tree: "New server", "Admin", and
"Preferences" for the account folder, as it has the theme and the keys too. Its page Account is called Security, Off-site backups
Storage, and Older copies Orphaned copies: no server here has them. On Mods, "Update all mods" is for that kind alone, and
"All updates" leads to those of every kind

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
    alone, without the navigation, with a way back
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
| New server, from a modpack | `/servers/new`, its modpack pages | boxes; "new server" is current in the tree |
| Users | `/admin/users` | the three links to other admin pages move to the tree |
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
- **Fields:** a line to type on, after a `>` as in the console, both ember with the focus. A list to pick from has an arrow too, and
  opens as the server list looks. Boxes to tick are `[x]`. Decided on 2027-01-01, for every field but the file editor; before,
  each had a full border
- **Where usability wins over the look:** the line below a field has a contrast of 3, so that it is seen as one. Tables stay tables
  on a desktop, without a box per row. The current tab and page have a mark besides their color
- **Phones:** the tables of files, mods, backups, users and roles become one block for each row, with the column's name before
  each value. Long names wrap or are cut with the whole name in `title`
- **Large screens:** the page is at most about 110rem wide, forms about 40rem. The console and lists take the width there is

## How it works
**The navigation**
- `Layout` gets one view for the tree, the line and the server list, built in Go for whole pages only: no query for blocks,
  images or downloads. It uses `panel.Servers`, so it has exactly the servers that the user has a role on. If that fails,
  the page still shows, the tree and the list say so, and the line has no count
- **States:** one `GET /servers/states` every 5 s answers with small elements for the tree, the line, the list and the count.
  The address names the current server, as the line shows that one
- **The tree** is 13rem wide and scrolls as a whole, with the current row in sight. A click on a server's name opens its
  Overview; the arrow beside it, a `<details>`, only unfolds it. The current server is unfolded, and so are admin and
  account on their pages; nothing else is remembered. About 17 characters of a name fit, the whole one is in `title`
- **The line, from 12i on, looks as the one on cblstk.dev:** 2.5rem high (2.75 on a phone or a touch screen), on `--base` like the
  page, without coloured parts, slanted ends or a border. First the mark of three blocks, which is the link to the start
  page and is called "cblstk" for screen readers; then the current server in ember with its state; "hide tree"; at the
  right, in grey, how many run and the user. What it has and does stays as in the next point, which describes 12b
- **The line** is 30 pixels high, and 44 on a phone or a touch screen. "cblstk" is a link to the start page, and underlined there;
  the user's name is a link to the account. Without a current server it says "Servers", without a state. On a phone the
  user's name is beside "account" in the tree instead
- **It covers nothing:** the page ends above it, a focused field stops above it (`scroll-padding`), and the console's height
  leaves room for it
- **The server list** is 28rem wide, so that a name of 32 characters fits, and has each state in words. It scrolls, the filter
  stays below it. The filter has the focus once it opens, but not on a touch screen, where that would bring up the
  keyboard. Typing filters, the arrows move, Enter opens the row with `>`, Escape closes
- **On a phone** the tree is the same `<nav>`, opened as a popover, as the server list is one everywhere: that works without
  JavaScript, closes with Escape and gives the focus back
- `theme.js` is loaded in the head without `defer`, and sets the theme and the hidden tree before the first paint. With
  storage blocked, both work until the page is left
- **Without JavaScript** the links, the folders, the server list and Menu work. Hiding the tree, the theme, the filter and the
  keys aren't offered, and the states stay as they were when the page was loaded

**Keys.** Decided on 2026-12-30:

| Key | What it does |
|---|---|
| `Space f`, `Ctrl+K` (`Cmd+K` on a Mac) | opens the server list |
| `Space e` | hides or shows the tree |
| `g o`, `g c`, `g f`, `g m`, `g b`, `g s` | Overview, Console, Files, Mods (or Plugins, Data packs), Backups, Settings |
| `j`, `k`, `h`, `l` | in the tree: down, up, fold, unfold |
| `Ctrl+J`, `Ctrl+K`, arrows | in the server list: down, up |
| `?` | opens the list of keys |

- In a field, the editor or the console only `Ctrl+K` does something. Space still presses a button that has the focus
- A `g` key follows a link that is on the page, so it offers no more than the user's role does
- The first key of two is forgotten after a second. On a keyboard layout without Latin letters the key's position counts
- "Keys" in the account folder turns all of them off, `Ctrl+K` too, per browser. The arrows, Enter and Escape in the server
  list stay. "Shortcuts" beside it opens the same window as `?`, which is made from the keys that the page has

**More keys.** Decided on 2026-12-30, after 12g. They follow the rules above: written on what they press where there is
something to press, none in a field, nothing with the keys off, and all of them in the Shortcuts window.

*Windows*, with the letters that Neovim has after `Ctrl+W`. They start with `Space w`, as in LazyVim, because `Ctrl+W` closes
the tab and a page can't stop that. `Ctrl+W` is listened for too, for the case that the panel is installed as an app and the
browser passes it on there. That is not known yet: if it doesn't work, it goes again. The windows are the tree, the page,
the small console on Overview, and the status line. There are no splits, and none are planned

| After `Space w` | What it does |
|---|---|
| `h` `j` `k` `l` | to the window on that side |
| `w` `W`, `p`, `t` `b` | to the next and the previous one, the one before, the first and the last |
| `<` `>`, `+` `-`, `=` | the tree's width, the small console's height, both back to normal |
| `c` or `q` | hides the tree, if it has the focus |
| `o` | shows the focused window alone, and a second time all of them again |
| `H` `L`, `J` `K` | the tree on the left or right, the small console below or above the boxes |

- Sizes and sides are kept per browser, and set by `theme.js` before the first paint, as the hidden tree is. On a phone only
  going to a window does something. `o` isn't remembered
- A window that got the focus by a key has a thin ember edge. A window that isn't there, such as a hidden tree, is passed over

*On the page*

| Key | What it does |
|---|---|
| `j` `k` | in a list: the row below and above. Without a list, or past its end: scroll |
| `l` or Enter, `h` | open the row; go to what the page is in, such as the folder above |
| `Ctrl+D` `Ctrl+U`, `g g` `G` | half a screen down and up, the top and the end |
| `i`, Escape | into the console's line for commands, and out of it |
| `/` | the search field of the page, or the server list if it has none |
| `Space s`, `Space x`, `Space b` | start, stop, back up the server that the page is about |

- The first `j` on a page with a list goes to the first row that is in sight. A row can have the focus itself, and Tab goes on
  to its buttons. It has an id, so that the focus stays when a list refreshes itself
- `Space x` asks first, in a window like the other ones, and Enter confirms: a key is easily hit by mistake. The button Stop
  works at once, as before. The three keys are there only for who may do that, and post what the buttons post
- In the server list Escape leaves the filter: then `j` and `k` move, `i` or `/` goes back, and a second Escape closes. With the
  keys off the first Escape closes, as before. In the Shortcuts window `j` and `k` scroll

*The keys pressed* are shown for two seconds in a small box at the bottom right, above the line, as plugins like showkeys do.
Only keys that do something, or that begin or could begin one of several: never what is typed in a field, so no password
and no command. In the file editor it is what is typed in normal mode. Hidden from screen readers

*Ace in the file editor* (14a), a library, with its own vim keys. Decided on 2027-01-02, in place of vim's keys by hand over the
textarea: it also has line numbers, colors and a search, and its files need no build step, which CodeMirror does
- **Where there is a mouse** it takes the place of the field, for everybody. On a touch screen and without JavaScript the
  field of today stays, and it is always what the form sends. So saving and the warning about unsaved changes don't change
- **Colors** for JSON, YAML, TOML and `.properties`, in the panel's own. What Ace would load beyond the files in
  web/static/vendor/ace is taken away, and the CSP stays as it is
- **Tab** leaves it, as today, so that nobody is caught in it
- **Vim is off at first**, with a button "Vim" above the editor that is kept per browser, as others who edit files here may not
  know it, and would be stuck in normal mode. Turning "Keys" off turns it off too. The status line shows the mode
- **Its keys** are those of Ace. These have to work: `h j k l`, `w b e W B E`, `0 ^ $`, `g g`, `G`, `{ }`, `%`, `f F t T ; ,`,
  `Ctrl+D Ctrl+U`, `/ ? n N * #`, `d c y > <` with a movement or with `i` or `a` and a word, quotes or brackets,
  `dd cc yy >> << D C Y x X s S r J ~`, `i a I A o O`, `v V g v`, `p P`, `u`, `Ctrl+R`, `.`, `z z`, with counts
- **Commands:** `:w` saves and stays in the editor (decided on 2027-01-01), `:wq` and `:x` send the form, as Save does, `:q` goes to
  the folder, but not with unsaved changes, and `:q!` does then too. A line number, and `:s` with `%` and `g`
- `Ctrl+W` in insert mode closes the tab, as in every web page: commit 14's warning has to be there first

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

**The new navigation** (decided on 2026-12-30; with letters, so that the later numbers stay)

12a. `refactor(web)`: the sidebar's code is called navigation; nothing visible changes\
12b. `feat(web)`: the status line, hiding the tree, Menu on a phone. The 80 pixels and the bar on top go\
12c. `feat(web)`: the server list, with its filter\
12d. `feat(web)`: the tree, with its folders\
12e. `feat(web)`: `Space f`, `Ctrl+K` and `Space e`, and turning the keys off\
12f. `feat(web)`: the `g` keys, and `j k h l` in the tree\
12g. `feat(web)`: the window with the list of keys

**Stop here** too: show it in both themes, on a desktop and on a phone, and wait for the maintainer's OK. Given on 2026-12-30,
with a tree whose rows line up and more keys:

12h. `style(web)`: the tree's rows line up\
12i. `style(web)`: the status line as on cblstk.dev\
12j. `feat(web)`: going to another window, `Space w` with `h j k l w W p t b`\
12k. `feat(web)`: sizes and sides of the windows, hiding, and one alone\
12l. `feat(web)`: the keys on a page, in the console, the server list and the Shortcuts window\
12m. `feat(web)`: starting, stopping and backing up by key\
12n. `feat(web)`: the keys pressed are shown

**Stop here** once more and show it.

**The other pages, continued**

13. `feat(web)`: Mods, project pages, updates and Modpack; selecting all\
13a. `style(web)`: fields, lists to pick from and boxes to tick, on every page\
13b. `feat(web)`: clearer names in the tree and on Mods
14. `feat(web)`: Files, and the editor with its warning\
14a. `feat(web)`: Ace in the editor, then its vim keys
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

Good places to start a new session: after 1, 7, 12, 12d, 12h, 12k, 12n, 14, 14a, 18 and 21.

## Tests
- **Tabs:** each address as admin, owner, operator, viewer and without a role: 200, 403 or 404, and the tabs that are linked.
  Every form answers with its own tab, also when it is refused
- **Old addresses:** the WebSocket and the page on `/console`, block and page on `/backups`, the redirect of `?upgrade=show`
- **Settings:** the sleep form leaves the schedule alone and the other way round; a refused value comes back as typed
- **Navigation:** in the tree, the line, the list and the answer with the states only the user's own servers; no admin links
  for others; 0, 1, 9 and 30 servers; names of 32 characters; a failed lookup; one current page at most, though every
  server's tabs are in the tree
- **Keys:** each role has those of its own tabs, and the window lists exactly the keys that the page has
- **Keys for the server:** `Space s`, `x` and `b` for each role, only those that the role may use; the question before stopping
- **Asking first:** each action in decision 14 has its question in the page
- **Errors:** a page for a browser, text for htmx, `fetch` and images; the same answer for a missing server and one without a
  role; no cause in it
- **Static files:** a year for fonts, 304 for an ETag that fits, new content after a change; the font's checksum
- **Looks that can be tested:** the contrast of every pair of text and background token, computed from the stylesheet;
  no hex value and no `style` with a color in a template; every icon beside text and hidden
- **The CSP** is byte for byte today's

**In a browser** (Chromium, driven by a script outside the repository), after commits 7, 12g, 12n, 18 and 21: every page, dark and
light, at 320, 768, 1280 and 2560 pixels, as admin and as viewer, and the server pages as operator and owner too:
- nothing scrolls sideways; no error in the browser's console; no request to another host
- a server name of 32 characters, 500 files, 30 servers, an empty panel
- all of a daily round by keyboard alone, with visible focus that stays through the refreshes
- without JavaScript: navigation, start and stop, backups, settings, asking first
- the navigation also at 390 pixels, with storage blocked, and when a phone is turned while Menu is open; no focused field
  behind the line
- the keys: none in a field, the editor or the console; off after a reload; a Cyrillic layout
- the box with the keys pressed: empty while a password, a command or text in insert mode is typed
- vim's keys: each one in the list above, pressed as a browser does it
- `Ctrl+W` with the panel installed as an app: by the maintainer, as a script can't press a key of the browser itself
- reduced motion; the panel stopped while a page is open; a session that has ended
- Firefox for the pages that use popovers and `<details>`, which the navigation does on every page

**Before asking to push:** `make check`, crapper and dryer on the changed Go files, mutator only if the maintainer says so,
`/security-review` and `/insecure-defaults:audit` (the handlers' role checks and error answers change), `shellcheck` if a
script changed.
**On the Pi, by the maintainer**, pulled and compiled there: a daily round on a desktop and on a phone, behind the proxy;
the server list's filter with the phone's keyboard open.

## With the release
- README: screenshots of the start page, Overview, Mods and Backups, dark and light, with demo data only
- Reported to the maintainer, not changed here: the pages of the wiki that describe where things are, and on cblstk.dev the
  card "New look" under Planned

## Not in it
- **Several mods at once** (v0.10.1): ticking mods in the search, which stay ticked while searching on, then one list with
  what they need and what conflicts, then installing all. It needs a method in internal/panel. Real progress, such as "3 of
  12 files", also needs a change to the node API, which that plan proposes. Until then a page says only that it is downloading
- Splits, with two pages beside each other
- A theme per user, a Restart button, a filter for files, other languages
- Several storages at once: the page only says more clearly that there is one
- Redirects after a form was sent: reloading such a page still asks to send it again, as today
- Any change to cblstk.dev or the wiki

## As built
Commits 1 to 23. The navigation in 1 to 12 is the first one, a sidebar; 12a to 12g replace it:
- **Fonts** end in the first 8 digits of their SHA-256, not in a number that is counted up: a test compares them, so that a
  changed font can't keep its name. `make icons` cuts the icon font to the list in `web/static/fonts/symbols.txt`
- **Icons** are on every button since commit 3, not page by page
- **Lists** become blocks where the page has less than 40rem of room, not only on a phone: beside the sidebar a small window
  has as little
- **The status line** comes first in the page, before the tree, so that a keyboard gets to "hide tree" and Menu before what
  they open. While the tree is open on a phone, Menu says Close. Since 12i the mark is an `<svg>` in the page, so that its blocks
  have the theme's colors as on cblstk.dev; since 18 the login page has it too, and no page the logo with a dark square. On the start page
  a thin ember line is below the mark. No text is on ember any more, so the test for that is gone
- **Without servers**, or when they can't be listed, the line has no count
- **The tree** calls the off-site page "Off-site", as 13rem have no room for more. Theme and "Log out" have their icons too.
  "Servers" is no longer in it: "cblstk" in the line leads to the start page. The arrow of a server is a button beside the
  link, called "Pages of" and the server's name for screen readers
- **The tree's rows** have three columns since 2026-12-30: the arrow, the mark or icon, and the name. So all names on the top level
  start at the same place, also those of admin and account, which have an icon too. What is in a folder is 10 pixels
  further in, the lines come from the middle of the arrow, and there is a little space around "new server" and the folders
- **The server list** starts at the current server, or at the first one. Typing moves `>` to the first server that fits, and
  the arrows go round at the ends. Its filter has the focus all the time: a screen reader hears the rows as its options.
  What it does is in `navigation.js`, which the keys will join; `theme.js` only sets the theme and the hidden tree
- **The keys** are written on what they press, in `data-press`: `navigation.js` looks for it there, so a page has no key for
  what isn't on it. On a phone `Space e` opens and closes Menu. Space alone doesn't scroll any more while the keys are on.
  On a Mac `Ctrl+K` stays the field's own, and moves up in the server list only
- **Into the tree** by keyboard: when `Space e` shows it, the current page there has the focus. In the tree a server is one
  row for `j` and `k`, without a stop at its arrow. `h` on a page folds its folder and goes to the folder's name
- **Going to another window** keeps the thin edge until the focus is in another one, or something is clicked. The tree gets the
  focus at the current page, the line at the mark, the page and the small console as a whole. Of the two on Overview, `h` and
  `l` go to the one that had the focus last. With a button in focus Space presses it, so `Space w` starts from anywhere else.
  `Ctrl+W` isn't in the Shortcuts window, as it is not known yet if it works. The skip link gives the page the focus, too
- **Sizes and sides:** the tree is 9 to 30rem wide, but at most half of the window, and the small console 8 to 48rem high. A step
  is 1rem and 2rem. `J`, `K`, `+` and `-` are listed on Overview only, where the small console is. What isn't shown isn't resized
- **One window alone** hides the tree as `Space e` does, without remembering it. The small console alone looks as on the Console
  tab. The line stays, and can't be alone. `Space e` ends it too, and so does a window that gets as narrow as a phone
- **With the console below the boxes** the Tab key still gets to it first: CSS's `reading-flow` would change that, but with it Tab
  leaves the page from its start in Chromium. The boxes have nothing to press while no install runs
- **The keys on a page** go to every row of every table, card and search result. `l` opens the server, the folder, the file in its
  editor or the project; a backup or a user has nothing to open. `h` leads to the folder above or to the page that is
  linked at the top, and from a server's Overview to the start page. On its other tabs it does nothing: `Space w h` that was typed too
  slowly ends in an `h` alone, which would leave a form that isn't saved. The editor has it since commit 14, with the
  warning about unsaved changes. On a box to tick the keys work as well, and Space ticks it
- **Scrolling** moves a row's focus along: after `Ctrl+D`, `g g` and `G` it is on a row that is in sight, and `j` after the mouse
  wheel starts at the first one that is. `j` and `k` scroll the console's output where it has the focus, and on the Console tab
- **The console:** Escape goes from its line to the console, so that `j` and `k` scroll it. `i` is there only for who may send
  commands, and does nothing while the server isn't running. The output takes no typing, but looks as if it did: with a
  click in it no key works but `Ctrl+K`, or a word typed there would press things. Tab and Escape get out of it, Tab with
  the keys off too: before 12l the terminal kept it
- **`/`** is written on the search field and on the button of the server list. Of several places with one key the last in the page
  counts, so a page's own come before those around it. Escape leaves the search field, too, and its text stays
- **`Space s`** is written on Start, and does nothing where that is dimmed, as with any key of a dimmed button. `Space x` presses a hidden button beside Stop, which opens
  the question while the server can be stopped. While it is open there are no other keys. The question is outside of the page's
  own part, so that the state's refresh doesn't close it, and it is seen with the tree alone, too. Its text names the server
- **`Space b`** stays on the page: what the backup does is said below the server's name, "Backing up..." and then when it was made or
  why it wasn't, until the page is left. The answer to `POST /servers/{id}/backups?on=head` is that alone, for htmx. On Backups it
  presses "Back up now", and the box there says it as before
- **The keys pressed:** the box has the last three, with those that belong together as one, such as `Space w h`. It stays for its two
  seconds on the page that a key leads to: what is in it is kept in the browser's session storage for that. The keys in the
  server list are shown too, but not the ones that the browser handles itself, such as Enter in the question before stopping.
  A `Space w` key is shown also where there is no window to go to
- **In the server list** none of the page's keys work. On a touch screen the list has the focus once it opens, so a keyboard
  that is connected moves in it at once. In the Shortcuts window `Ctrl+D`, `Ctrl+U`, `g g` and `G` scroll as well
- **The window with the keys** is called Shortcuts, as its button is, and is in the middle. It is built in Go, from the same
  keys that are on the buttons and links. With the keys off it can still be opened by its button, and says that they are off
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
- **Mods:** what is done with the ticked ones is in a bar above the list, not below it: "All", how many are chosen, and the buttons,
  which are dimmed while there are none. On a desktop it stays in sight while the list scrolls. Ticks stay after a change that
  was refused, for example as the server runs. Without JavaScript there is no "All", and the buttons are never dimmed
- **What is switched off** is a group of its own at the end of the list, below "Switched off (3)", and grey: a word after the name
  was easy to miss. Decided on 2027-01-02. Secondary text looks like any other in light, so the line below a name is grey too
- **The search** is in one box with its filters and what it found, two or three beside each other where there is room. "Add from
  Modrinth" above the list leads down to it, as the list can be long
- **A project's page** has Install and its facts in boxes beside the text, and above it where there is little room. The modpacks for
  a new server have the same page, and the same box with the search
- **Updates and Modpack** have their button above the list of what changes, which can be long
- **Fields** are only in the stylesheet: the `>` and the arrow are drawn on the label, so each field has to be the last thing in its
  own, which a test checks. An open list is the browser's own where a page can't style it, as in Firefox 159
- **Ace** differs from Neovim in details that were left as they are: `da"` leaves the space after the quotes, and after `P` and `:s` the
  cursor is at another character of the same line. `Y` is set to what Neovim does. What is typed after `:` and `/` is shown at the
  bottom of the editor, and the mode in the status line. The files in web/static/vendor/ace are as published
- **Files:** a file's name opens it in the editor, so there is no "Edit" beside it. Upload and New folder are boxes below the list,
  with a link to them above it
- **The editor** takes the height that the window has left, as the console does, so that Save is in sight. Beside it "Not saved yet"
  is said while the text isn't the file's, and then the browser asks, in its own words, before the page is left by a link, a key, a
  reload or closing the tab. What could not be saved counts as that too. Saving leads to the folder, as before
- **New server** has the boxes Software (or Modpack), Server and Machine, with the EULA and Create below them all, in sight without
  scrolling on a desktop. Choosing a loader is still a form of its own, as it has to work without JavaScript: its field is in the
  Software box, and belongs to that form by its `form` attribute
- **Alerts** has a box for each place they go to, and below those a box for each way to add one. **Login providers** has the box that
  adds one after those that are set up. What a change did is said at the top of these pages, not in its box: the page starts
  there again, and the box can be far below. On **Users**, a name that was refused stays in the form
- **Storage** opens the form for the kind that is set up, or S3. The kinds are tabs in the box, and a click replaces only that box. An
  address with another `?storage=` is a 404. The hint to keep the passphrase somewhere else is not repeated in the form for
  another storage, which takes the passphrase that there is
- **Security** has two columns, as Two-factor login is long while its QR code is there: what logs you in, and beside it the second
  factor and the accounts elsewhere. An account without a password has one box, which says who logs it in
- **Log in** has no bar with the name on top any more, as the name is above the box: only the button for the theme is there. The
  blocks fall again after a login that was refused, which takes 0.7 s and holds nothing up
- **Error pages** have the mark, what is wrong, what to do about it and "To the start page", in place of a link back: the browser
  sends no address of the page before. They also come for an address or a method that there is nothing for. An image
  of Modrinth's that can't be fetched, opened by itself, has its own words there. The navigation is left out also when a page
  with it could not be built, as it may be what failed
- **A busy button** has dots in place of its icon, and nothing spins. Pressing it again, or Enter in a field of its form, does
  nothing until the answer is there. So it is also over when the browser is told to stop, or to stay on a page that isn't saved
- **The notice** is at the top of the page and stays in sight while it scrolls. The navigation's request every 5 s finds out, with
  or without a proxy in between, and waits 10 s at most. It goes by itself. Without servers nothing asks, and it can't show
  before a button is pressed
- **Times** keep their look, without "UTC" once they are in the browser's zone: hovering over one shows UTC. Passkeys have only
  the day, which follows the zone too. The days that Modrinth gives for a project or a version stay as they are there
- **Little was left over** in the stylesheet, as each commit took its own along. A test keeps classes from being left over, in
  the stylesheet and in the templates. Rules for what is there only together were compared once with all pages of the web tests
- **The pictures in the README** are of a panel with invented servers and players, whose Minecraft is a stand-in that writes a log and
  answers a ping. The icons of mods are left out, as they belong to their projects and some show Minecraft's textures. They are in
  docs/screenshots, two pixels for each of the page's, with 128 colors
- **No page is kept by htmx** in the browser's storage since the security review: the copy it made of Storage, when another kind was
  picked there, outlived the logout. It had the storage's address and user name, no password
- **The checks on the branch, on 2027-01-02:** all that `make check` runs passes, with `internal/panel` and `internal/web` in parts at
  once. crapper has every function under 10, dryer finds no duplicates after two functions were made one, and `govulncheck` finds
  nothing. The security review had no findings, but a note below what it reports led to the point before this one. The
  insecure-defaults audit of `internal/web` had none either. No shell script changed
- **In Firefox,** by a script: 21 pages at 320 and 1280 pixels, the server list and the window with the keys, a question, Menu on a
  phone, Ace and the times. Nothing scrolls sideways, and there are no errors in the console
- **mutator was not run.** Decided on 2027-01-02, as it takes too long on this many files
- **Not done yet:** the check on the Pi; `Ctrl+W` in the installed app. With the release, the
  README's status and install commands and the changelog get v0.10.0 and its date
