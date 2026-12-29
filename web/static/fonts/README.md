# Fonts

The 8 characters at the end of a font's name are the start of its SHA-256. Browsers keep a font for a
year, by its name, so the name has to change with its content. `go test ./web/static` checks that.

- **JetBrains Mono** 2.304, Regular and Bold: OFL-1.1, see `OFL.txt`
- **SymbolsNerdFont-subset**: the icons, cut from `SymbolsNerdFont-Regular.ttf` of Nerd Fonts 3.5.1. Only
	`nf-md-*` and `nf-linux-*` may be in it: `SYMBOLS-LICENSE.txt` covers no others
	- https://github.com/ryanoasis/nerd-fonts/releases/download/v3.5.1/NerdFontsSymbolsOnly.zip
	- SHA-256 of the zip `fdca3682534f6f65e1ccb2345b0362ccf67d9b8eca7c8025330946e93e2473bc`, as the release says
	- SHA-256 of the font in it `2839f0a572d4559f3f17a6fb74b8772e183f0c0a47150998ab194932cad55829`

To add an icon: put it in `symbols.txt` and in `web/templates/icons.go`, where a test compares the two, then cut
the subset anew. This needs fonttools and brotli for Python, checks the font's SHA-256 first, and puts the new name
in the stylesheet:

	make icons SYMBOLS=/path/to/SymbolsNerdFont-Regular.ttf
