# Vendored browser libraries

Copied unchanged from the npm registry tarballs below, each checked against
the registry's sha512 `integrity` before unpacking. No npm install, no CDN.
`SHA256SUMS` pins every file; `go test ./web/static` fails if one changes.
Run `sha256sum -c SHA256SUMS` in this directory to check by hand.

| Directory | Package | Version | License | Files |
|---|---|---|---|---|
| ace | ace-builds | 1.45.2 | BSD-3-Clause | src-min-noconflict/: ace.js, keybinding-vim.js, ext-searchbox.js, and mode-*.js for json, yaml, toml and properties |
| htmx | htmx.org | 2.0.11 | 0BSD | dist/htmx.min.js |
| qrcode-generator | qrcode-generator | 2.0.4 | MIT | dist/qrcode.js |
| xterm | @xterm/xterm | 6.0.0 | MIT | lib/xterm.js, css/xterm.css |
| xterm-addon-fit | @xterm/addon-fit | 0.11.0 | MIT | lib/addon-fit.js |

Tarballs and their integrity:

- https://registry.npmjs.org/ace-builds/-/ace-builds-1.45.2.tgz
  sha512-a0IADaETGBnBW5CIkniUJn7F+NyTuHWKqlv1A8FXaMmFflJsMGnU3TzkiyslInqIZ3odfcVKOdXBGIKBefzFDA==
- https://registry.npmjs.org/htmx.org/-/htmx.org-2.0.11.tgz
  sha512-Thx/WtpeOQqSrqBCw/A1cwGJGg4UrVa3+sW0GmrM3p4gJgO89ecH4qtbnyzDDWFvBTqjnIMCgELTNt636dtamA==
- https://registry.npmjs.org/qrcode-generator/-/qrcode-generator-2.0.4.tgz
  sha512-mZSiP6RnbHl4xL2Ap5HfkjLnmxfKcPWpWe/c+5XxCuetEenqmNFf1FH/ftXPCtFG5/TDobjsjz6sSNL0Sr8Z9g==
- https://registry.npmjs.org/@xterm/xterm/-/xterm-6.0.0.tgz
  sha512-TQwDdQGtwwDt+2cgKDLn0IRaSxYu1tSUjgKarSDkUM0ZNiSRXFpjxEsvc/Zgc5kq5omJ+V0a8/kIM2WD3sMOYg==
- https://registry.npmjs.org/@xterm/addon-fit/-/addon-fit-0.11.0.tgz
  sha512-jYcgT6xtVYhnhgxh3QgYDnnNMYTcf8ElbxxFzX0IZo+vabQqSPAjC3c1wJrKB5E19VwQei89QCiZZP86DCPF7g==

None of them has dependencies or install scripts. The qrcode-generator
tarball has no LICENSE file (its header and package.json say MIT), so its
LICENSE comes from the upstream repository:
https://github.com/kazuhikoarase/qrcode-generator/blob/master/LICENSE The source maps the
xterm files point to are not vendored; browsers only ask for them with
devtools open.

To update: download the new tarball, check its integrity against
`https://registry.npmjs.org/<package>` (`versions.<v>.dist.integrity`),
copy the same files, regenerate `SHA256SUMS`, and update this table.
