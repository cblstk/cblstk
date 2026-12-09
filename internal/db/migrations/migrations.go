// Package migrations holds the SQL migrations as NNNN_name.sql files,
// applied in order by package db.
package migrations

import "embed"

// FS holds every migration file.
//
//go:embed *.sql
var FS embed.FS
