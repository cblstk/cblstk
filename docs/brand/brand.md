# cblstk brand

## Name
- Product: cblstk [cobblestack], written lowercase; full name "Cobblestack" in titles/meta
- Binary: cblstk; domain: cblstk.dev
- Hero: `cblstk [cobblestack]`, IPA /ˈkɒb.əl.stæk/ below in smaller, dimmer text
- "stk" is always rendered in ember, but for the word on an ember ground, as in the panel's status line: there it has one color

## Typography
- JetBrains Mono everywhere (self-hosted woff2, no Google Fonts at runtime)
- The console uses the same embedded font, not one installed on the computer
- Icons: a self-hosted subset of Symbols Nerd Font, only `nf-md-*` and `nf-linux-*`, with its license. Always with text,
	and hidden from screen readers

## Colors (Rosé Pine based, dark is default)
The same as on cblstk.dev (decided on 2026-12-29). Light is Rosé Pine Dawn, darker where text needs it.

| Token | Dark | Light | For |
|---|---|---|---|
| `--base` | #191724 | #FAF4ED | the page |
| `--surface` | #1F1D2E | #FFFAF3 | input fields |
| `--overlay` | #26233A | #F2E9E1 | bars, what is selected |
| `--text` | #E0DEF4 | #575279 | text |
| `--secondary` | #908CAA | #575279 | hints and other small secondary text |
| `--subtle` | #908CAA | #797593 | large text and marks; too faint in light for small text |
| `--muted` | #6E6A86 | #9893A5 | borders only, never text |

These pass AA (4.5) as small text on all three backgrounds, in both themes:

| Token | Dark | Light | Means |
|---|---|---|---|
| `--ember` | #EF8E7A | #A34733 | servers, links, main actions |
| `--iris` | #C4A7E7 | #725C8A | admin and account |
| `--foam` | #9CCFD8 | #286983 | running, success |
| `--gold` | #F6C177 | #8F5B0E | starting, stopping, warnings |
| `--love` | #EB6F92 | #9C4B62 | crashed, errors, deleting |

- In light, large text, borders and marks can also have the brighter ember #B4553F (`--accent`), gold #EA9D34 (`--warn`)
	and love #B4637A (`--error`). In dark these are the same as above
- In the panel a color always has the meaning above. cblstk.dev uses the same colors for its sections
- The console is dark in both themes: #13111C, its text #E0DEF4
- It is a terminal in one box, as on cblstk.dev: a bar (#26233A) with the name, the state and the buttons, the log with dimmed
	times, and an ember `>` before the line for commands

## Server states
- running: foam. starting and stopping: gold. crashed: love. stopped and sleeping: the color of secondary text
- State must also be shown as text and by the shape of its icon, never by color alone
- The panel's tree and status line have no room for the text: there the shape and the color show it, with the name in the
	tooltip and for screen readers. The server list, the start page and the server's own page have it as text

## Navigation of the panel
In the style of Neovim (decided on 2026-12-30):
- A tree on the left, as in neo-tree: servers, admin and account are folders, with thin lines to what is in them. A
	server has the mark of its state and its tabs have ember icons; admin and account are iris
- A status line at the bottom, on `--surface`: "cblstk" on ember, the current server on `--overlay`, with slanted ends
- The server list, as in Telescope: a box with an ember border and its title in it, `>` before the row that Enter opens, and
	the filter at the bottom
- The list of keys is the same kind of box, in the middle of the window, with each key on `--overlay`
- Text on ember is `--base` on `--ember`, never on `--accent`, which is too bright for it in light

## Logo
- Three stacked slabs, top slab in ember (the "awake" server)
- Variants: full, 32 px, 16 px favicon, on light background
- No Minecraft assets, logos or textures anywhere

## Theme switching
- Auto, light or dark, with a button. Auto follows the system and is the default; dark if the system says nothing
- Stored per browser, as on cblstk.dev
