package main

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner/systemd"
)

// runnerKind is how cblstk all runs servers: its -runner flag.
type runnerKind struct {
	name string
	// dirMode is the mode of the data directory, servers/ and specs/.
	// Under the system manager each server runs as its own user, which
	// must reach its template and its spec by name, without listing them;
	// otherwise only cblstk's own user needs them.
	dirMode fs.FileMode
	// persists means servers are systemd units that outlive cblstk.
	persists bool
}

var (
	// runProcess runs servers as children of cblstk, as its own user; for
	// dev and containers.
	runProcess = runnerKind{name: "process", dirMode: 0o700}
	// runSystemd runs a unit per server under the system manager, each
	// with its own user.
	runSystemd = runnerKind{name: "systemd", dirMode: 0o711, persists: true}
	// runSystemdUser runs a unit per server under the user's manager
	// (systemctl --user); for dev.
	runSystemdUser = runnerKind{name: "systemd-user", dirMode: 0o700, persists: true}
)

func parseRunnerKind(s string) (runnerKind, error) {
	for _, k := range []runnerKind{runProcess, runSystemd, runSystemdUser} {
		if k.name == s {
			return k, nil
		}
	}
	return runnerKind{}, fmt.Errorf("unknown runner %q: want process, systemd or systemd-user", s)
}

// shutdownMessage is what cblstk all prints as it shuts down: only the
// process runner's servers end with it.
func (k runnerKind) shutdownMessage() string {
	if k.persists {
		return "cblstk: shutting down; servers keep running"
	}
	return "cblstk: stopping servers"
}

// specsDir is where the systemd runners write the servers' specs.
func specsDir(data string) string { return filepath.Join(data, "specs") }

// prepareData sets the modes of the data directory, absolute, and of the
// directories in it for kind, making specs/ for the systemd runners.
func prepareData(data string, kind runnerKind) error {
	dirs := []string{data, filepath.Join(data, "servers")}
	if kind.persists {
		dirs = append(dirs, specsDir(data))
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, kind.dirMode); err != nil {
			return fmt.Errorf("data directory: %w", err)
		}
		if err := os.Chmod(dir, kind.dirMode); err != nil {
			return fmt.Errorf("data directory: %w", err)
		}
	}
	return nil
}

// newRunner returns the runner for kind on the data directory, absolute.
// A systemd runner first checks that the installed server unit belongs to
// this data directory.
func newRunner(ctx context.Context, kind runnerKind, data string, log *slog.Logger) (runner.Runner, error) {
	r := &systemd.Runner{Mode: systemd.ModeSystem, Specs: specsDir(data), Runtime: "/run", Log: log}
	switch kind {
	case runProcess:
		return &runner.Process{Root: filepath.Join(data, "servers")}, nil
	case runSystemdUser:
		r.Mode, r.Runtime = systemd.ModeUser, os.Getenv("XDG_RUNTIME_DIR")
		if !filepath.IsAbs(r.Runtime) {
			return nil, fmt.Errorf("runner systemd-user: XDG_RUNTIME_DIR %q is not an absolute directory: is there a user manager?", r.Runtime)
		}
	}
	if err := r.CheckUnit(ctx); err != nil {
		return nil, fmt.Errorf("runner: %w", err)
	}
	return r, nil
}
