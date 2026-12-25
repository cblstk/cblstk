package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/db"
	"git.h0stb3rry.org/cblstk/cblstk/internal/node"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// runCLI runs the command line and returns its exit code and output.
func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(t.Context(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestServerAddAndList(t *testing.T) {
	data := t.TempDir()
	code, stdout, stderr := runCLI(t, "server", "add", "-data", data, "-name", "demo", "-jar", "server.jar",
		"-java-args", "-XX:+UseG1GC  -Xss1M", "-mem", "1024")
	if code != exitOK {
		t.Fatalf("server add: exit %d, stderr %q", code, stderr)
	}
	checkOutput(t, "stdout", stdout, `added server 1 "demo"`)

	other := filepath.Join(data, "servers", "team", "smp")
	if code, _, stderr := runCLI(t, "server", "add", "-data", data, "-name", "smp", "-dir", other, "-jar", "paper.jar", "-port", "25566"); code != exitOK {
		t.Fatalf("server add with -dir: exit %d, stderr %q", code, stderr)
	}

	code, stdout, stderr = runCLI(t, "server", "list", "-data", data)
	if code != exitOK {
		t.Fatalf("server list: exit %d, stderr %q", code, stderr)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 3 {
		t.Fatalf("server list printed %d lines, want a header and 2 servers:\n%s", len(lines), stdout)
	}
	for i, want := range [][]string{
		{"ID", "NAME", "STATE", "MEM", "PORT", "DIR"},
		{"1", "demo", "stopped", "1024", "25565", filepath.Join(data, "servers", "demo")},
		{"2", "smp", "stopped", "2048", "25566", other},
	} {
		if got := strings.Fields(lines[i]); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("line %d = %q, want fields %q", i, lines[i], want)
		}
	}

	// The data directory and its servers directory are owner-only.
	for _, dir := range []string{data, filepath.Join(data, "servers")} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if dir != data && info.Mode().Perm() != 0o700 {
			t.Errorf("%s mode = %o, want 700", dir, info.Mode().Perm())
		}
	}
}

func TestServerCommandErrors(t *testing.T) {
	data := t.TempDir()
	if code, _, stderr := runCLI(t, "server", "add", "-data", data, "-name", "demo", "-jar", "server.jar"); code != exitOK {
		t.Fatalf("server add: exit %d, stderr %q", code, stderr)
	}
	tests := []struct {
		name       string
		giveArgs   []string
		wantCode   int
		wantStderr string
	}{
		{name: "no subcommand", giveArgs: []string{"server"}, wantCode: exitUsage, wantStderr: "Usage: cblstk server"},
		{name: "unknown subcommand", giveArgs: []string{"server", "rm"}, wantCode: exitUsage, wantStderr: `unknown server command "rm"`},
		{name: "add without a jar", giveArgs: []string{"server", "add", "-data", data, "-name", "x"}, wantCode: exitUsage, wantStderr: "jar must be"},
		{name: "add with a bad name", giveArgs: []string{"server", "add", "-data", data, "-name", "Bad", "-jar", "s.jar"}, wantCode: exitUsage, wantStderr: "name must be"},
		{name: "add outside the servers dir", giveArgs: []string{"server", "add", "-data", data, "-name", "x", "-dir", "/tmp", "-jar", "s.jar"}, wantCode: exitUsage, wantStderr: "dir must be"},
		{name: "add a taken name", giveArgs: []string{"server", "add", "-data", data, "-name", "demo", "-jar", "s.jar"}, wantCode: exitError, wantStderr: "already taken"},
		{name: "add a taken port", giveArgs: []string{"server", "add", "-data", data, "-name", "x", "-jar", "s.jar"}, wantCode: exitError, wantStderr: "server demo has port 25565"},
		{name: "add with small memory", giveArgs: []string{"server", "add", "-data", data, "-name", "x", "-jar", "s.jar", "-mem", "100"}, wantCode: exitUsage, wantStderr: "memory must be"},
		{name: "add with stray arguments", giveArgs: []string{"server", "add", "-data", data, "extra"}, wantCode: exitUsage, wantStderr: "takes no arguments"},
		{name: "list with stray arguments", giveArgs: []string{"server", "list", "extra"}, wantCode: exitUsage, wantStderr: "takes no arguments"},
		{name: "list -h", giveArgs: []string{"server", "list", "-h"}, wantCode: exitOK, wantStderr: "-data"},
		{name: "add with an unusable data dir", giveArgs: []string{"server", "add", "-data", "/proc/cblstk", "-name", "x", "-jar", "s.jar"}, wantCode: exitError, wantStderr: "cblstk server add:"},
		{name: "list with an unusable data dir", giveArgs: []string{"server", "list", "-data", "/proc/cblstk"}, wantCode: exitError, wantStderr: "cblstk server list:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, stderr := runCLI(t, tt.giveArgs...)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d (stderr %q)", code, tt.wantCode, stderr)
			}
			checkOutput(t, "stderr", stderr, tt.wantStderr)
		})
	}
}

func TestAllOpensDataDir(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // already canceled: open everything, then shut down cleanly
	var stdout, stderr bytes.Buffer
	if code := run(ctx, []string{"all", "-addr", "127.0.0.1:0", "-data", data}, &stdout, &stderr); code != exitOK {
		t.Fatalf("all: exit %d, stderr %q", code, stderr.String())
	}
	for _, path := range []string{filepath.Join(data, "cblstk.db"), filepath.Join(data, "servers")} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("all did not create %s: %v", path, err)
		}
	}
	checkOutput(t, "stdout", stdout.String(), "no users yet: create the first admin with cblstk user add -name <name> -admin")

	if code, _, stderr := runCLI(t, "user", "add", "-data", data, "-name", "root", "-admin"); code != exitOK {
		t.Fatalf("user add: exit %d, stderr %q", code, stderr)
	}
	stdout.Reset()
	if code := run(ctx, []string{"all", "-addr", "127.0.0.1:0", "-data", data}, &stdout, &stderr); code != exitOK {
		t.Fatalf("all: exit %d, stderr %q", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "no users yet") {
		t.Errorf("all says there are no users after one was added: %q", stdout.String())
	}
	if code := run(t.Context(), []string{"all", "-addr", "127.0.0.1:0", "-data", "/proc/cblstk"}, &stdout, &stderr); code != exitError {
		t.Errorf("all with an unusable data dir: exit %d, want %d", code, exitError)
	}
}

// TestStackStopsServersOnClose runs a fake Minecraft server through the real
// runner, node and panel, backs it up while it runs, and checks that closing
// the stack stops it gracefully and records the stop.
func TestStackStopsServersOnClose(t *testing.T) {
	data := t.TempDir()
	fakemc := filepath.Join(t.TempDir(), "fakemc")
	if out, err := exec.Command("go", "build", "-o", fakemc, "../../internal/runner/testdata/fakemc").CombinedOutput(); err != nil {
		t.Fatalf("build fakemc: %v\n%s", err, out)
	}
	if code, _, stderr := runCLI(t, "server", "add", "-data", data, "-name", "demo", "-jar", "server.jar", "-java", fakemc, "-mem", "512"); code != exitOK {
		t.Fatalf("server add: %s", stderr)
	}
	serverDir := filepath.Join(data, "servers", "demo")
	if err := os.MkdirAll(serverDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(serverDir, "server.jar"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	var logs bytes.Buffer
	st, err := openStack(ctx, allConfig{data: data, kind: runProcess, backupMaxMB: node.DefaultBackupMaxMB}, panel.ReleaseCheck{}, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatalf("openStack: %v", err)
	}
	// Backups live in the data directory, private to cblstk.
	if info, err := os.Stat(filepath.Join(data, "backups")); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("backups directory: %v, %v; want mode 0700", info, err)
	}
	if err := st.panel.Start(ctx, panel.CLI, 1); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitState(t, st.panel, nodeapi.StateRunning)
	liveBackup(t, st.node, nodeapi.Server{ID: 1, Dir: serverDir, Jar: "server.jar", JavaPath: fakemc, MemLimitMB: 512, Port: 25565})

	if err := st.close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
	if logs.Len() != 0 {
		t.Errorf("logs: %s", logs.String())
	}

	// Read the database directly: a new panel would reconcile and hide a
	// stop that was never recorded.
	database, err := db.Open(ctx, filepath.Join(data, "cblstk.db"))
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer database.Close()
	var state, stoppedAt string
	if err := database.QueryRowContext(ctx, `SELECT s.state, coalesce(u.stopped_at, '')
		FROM servers s JOIN usage u ON u.server_id = s.id WHERE s.id = 1`).Scan(&state, &stoppedAt); err != nil {
		t.Fatal(err)
	}
	if state != "stopped" || stoppedAt == "" {
		t.Errorf("after close: state %q, usage stopped_at %q; want stopped and set", state, stoppedAt)
	}
}

func waitState(t *testing.T, svc *panel.Service, want nodeapi.State) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		srv, err := svc.Server(context.Background(), panel.CLI, 1)
		if err == nil && srv.State == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("server 1 never reached %s", want)
}

// liveBackup backs up the running server s through the real runner: the
// node tells fakemc to save its world first.
func liveBackup(t *testing.T, nd *node.Local, s nodeapi.Server) {
	t.Helper()
	if err := nd.Backup(t.Context(), s, nodeapi.BackupManual); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		b, err := nd.Backups(t.Context(), s.ID)
		if err != nil {
			t.Fatalf("Backups: %v", err)
		}
		if b.Task == nodeapi.TaskNone {
			if len(b.List) != 1 || b.Last.Failed {
				t.Fatalf("after a live backup: %+v, want one backup and no failure", b)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the live backup did not end")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
