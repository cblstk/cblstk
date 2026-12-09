# Vendored browser libraries

Copied unchanged from the npm registry tarballs below, each checked against
the registry's sha512 `integrity` before unpacking. No npm install, no CDN.
`SHA256SUMS` pins every file; `go test ./web/static` fails if one changes.
Run `sha256sum -c SHA256SUMS` in this directory to check by hand.

| Directory | Package | Version | License | Files |
|---|---|---|---|---|
| htmx | htmx.org | 2.0.11 | 0BSD | dist/htmx.min.js |
| xterm | @xterm/xterm | 6.0.0 | MIT | lib/xterm.js, css/xterm.css |
| xterm-addon-fit | @xterm/addon-fit | 0.11.0 | MIT | lib/addon-fit.js |

Tarballs and their integrity:

- https://registry.npmjs.org/htmx.org/-/htmx.org-2.0.11.tgz
  sha512-Thx/WtpeOQqSrqBCw/A1cwGJGg4UrVa3+sW0GmrM3p4gJgO89ecH4qtbnyzDDWFvBTqjnIMCgELTNt636dtamA==
- https://registry.npmjs.org/@xterm/xterm/-/xterm-6.0.0.tgz
  sha512-TQwDdQGtwwDt+2cgKDLn0IRaSxYu1tSUjgKarSDkUM0ZNiSRXFpjxEsvc/Zgc5kq5omJ+V0a8/kIM2WD3sMOYg==
- https://registry.npmjs.org/@xterm/addon-fit/-/addon-fit-0.11.0.tgz
  sha512-jYcgT6xtVYhnhgxh3QgYDnnNMYTcf8ElbxxFzX0IZo+vabQqSPAjC3c1wJrKB5E19VwQei89QCiZZP86DCPF7g==

None of the three has dependencies or install scripts. The source maps the
xterm files point to are not vendored; browsers only ask for them with
devtools open.

To update: download the new tarball, check its integrity against
`https://registry.npmjs.org/<package>` (`versions.<v>.dist.integrity`),
copy the same files, regenerate `SHA256SUMS`, and update this table.
