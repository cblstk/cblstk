package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner/systemd"
)

// runRunServer is cblstk run-server, the supervisor a server's systemd unit
// runs as the server's user. It is not in the help text: people never run
// it. It exits with the server's exit status.
func runRunServer(ctx context.Context, args []string, stderr io.Writer) int {
	fs := newFlagSet("run-server", stderr)
	id := fs.Int64("id", 0, "the server's ID, from the unit's instance name")
	specs := fs.String("specs", "", "the absolute directory holding <id>.json, the server's spec")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if *id < 1 {
		fmt.Fprintln(stderr, "cblstk run-server: -id must be a server ID, 1 or more")
		return exitUsage
	}
	if !filepath.IsAbs(*specs) {
		fmt.Fprintln(stderr, "cblstk run-server: -specs must be an absolute directory")
		return exitUsage
	}
	sup, err := systemd.SupervisorFromEnv(*id, *specs, os.Getenv)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk run-server: %v\n", err)
		return exitError
	}
	// Only the supervisor talks to systemd: java must not inherit the
	// notify socket.
	_ = os.Unsetenv(systemd.EnvNotify)
	sup.Log = slog.New(slog.NewTextHandler(stderr, nil))
	code, err := sup.Run(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk run-server: %v\n", err)
		return max(code, exitError)
	}
	return code
}
