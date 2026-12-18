package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner/systemd"
)

// runRunFiles is cblstk run-files, the helper a server's files unit runs
// as the server's user: it serves cblstk one request, to pack the world or
// restore it. It is not in the help text: people never run it. It exits 0
// when the request succeeded, and 1 with the cause on stderr, which is the
// unit's journal.
func runRunFiles(ctx context.Context, args []string, stderr io.Writer) int {
	fs := newFlagSet("run-files", stderr)
	id := fs.Int64("id", 0, "the server's ID, from the unit's instance name")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if *id < 1 {
		fmt.Fprintln(stderr, "cblstk run-files: -id must be a server ID, 1 or more")
		return exitUsage
	}
	unit, err := systemd.UnitFromEnv(*id, os.Getenv)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk run-files: %v\n", err)
		return exitError
	}
	if err := systemd.Undumpable(); err != nil {
		fmt.Fprintf(stderr, "cblstk run-files: %v\n", err)
		return exitError
	}
	h := &systemd.FilesHelper{Unit: unit, Log: slog.New(slog.NewTextHandler(stderr, nil))}
	if err := h.Run(ctx); err != nil {
		fmt.Fprintf(stderr, "cblstk run-files: %v\n", err)
		return exitError
	}
	return exitOK
}
