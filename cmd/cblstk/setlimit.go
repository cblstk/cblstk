package main

import (
	"context"
	"fmt"
	"io"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner/systemd"
)

// runSetLimit is cblstk set-limit, which a limit unit runs, as root under
// the system manager: it sets one server's memory limit. It is not in the
// help text: people never run it. Its flags are the unit's own text and the
// unit's instance name; it reads nothing else.
func runSetLimit(ctx context.Context, args []string, stderr io.Writer) int {
	fs := newFlagSet("set-limit", stderr)
	modeName := fs.String("mode", "", "the systemd manager: system or user")
	name := fs.String("limit", "", "the server's ID and its limit in MB, <id>-<MB>: the unit's instance name")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	mode, err := systemd.ParseMode(*modeName)
	if err != nil {
		return usageError(stderr, "cblstk set-limit: %v\n", err)
	}
	limit, err := systemd.ParseLimit(*name)
	if err != nil {
		return usageError(stderr, "cblstk set-limit: %v\n", err)
	}
	r := &systemd.Runner{Mode: mode}
	if err := r.ApplyLimit(ctx, limit); err != nil {
		fmt.Fprintf(stderr, "cblstk set-limit: %v\n", err)
		return exitError
	}
	return exitOK
}
