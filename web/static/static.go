// Package static embeds the panel's static assets. The web package serves
// them under /static/.
package static

import "embed"

// FS holds the assets. List new top-level files or directories here.
//
//go:embed *.svg *.png *.webmanifest css fonts js vendor
var FS embed.FS
