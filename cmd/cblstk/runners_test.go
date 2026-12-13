package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestParseRunnerKind(t *testing.T) {
	tests := []struct {
		give    string
		want    runnerKind
		wantErr bool
	}{
		{give: "process", want: runProcess},
		{give: "systemd", want: runSystemd},
		{give: "systemd-user", want: runSystemdUser},
		{give: "", wantErr: true},
		{give: "Systemd", wantErr: true},
		{give: "docker", wantErr: true},
	}
	for _, tt := range tests {
		got, err := parseRunnerKind(tt.give)
		if got != tt.want || (err != nil) != tt.wantErr {
			t.Errorf("parseRunnerKind(%q) = %v, %v; want %v, error %t", tt.give, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestPrepareData(t *testing.T) {
	tests := []struct {
		kind      runnerKind
		wantMode  fs.FileMode
		wantSpecs bool
	}{
		// Under the system manager every server has its own user, which
		// must reach its template and its spec, by name only.
		{kind: runSystemd, wantMode: 0o711, wantSpecs: true},
		// The other runners run servers as cblstk's own user.
		{kind: runSystemdUser, wantMode: 0o700, wantSpecs: true},
		{kind: runProcess, wantMode: 0o700},
	}
	for _, tt := range tests {
		data := t.TempDir()
		servers := filepath.Join(data, "servers")
		if err := os.Mkdir(servers, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(data, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := prepareData(data, tt.kind); err != nil {
			t.Fatalf("prepareData(%v): %v", tt.kind, err)
		}
		dirs := []string{data, servers}
		if tt.wantSpecs {
			dirs = append(dirs, filepath.Join(data, "specs"))
		}
		for _, dir := range dirs {
			info, err := os.Stat(dir)
			if err != nil {
				t.Errorf("runner %v: %v", tt.kind, err)
			} else if info.Mode().Perm() != tt.wantMode {
				t.Errorf("runner %v: %s is %v, want %v", tt.kind, dir, info.Mode().Perm(), tt.wantMode)
			}
		}
		if _, err := os.Stat(filepath.Join(data, "specs")); !tt.wantSpecs && err == nil {
			t.Errorf("runner %v made a specs directory", tt.kind)
		}
		// Running it again changes nothing.
		if err := prepareData(data, tt.kind); err != nil {
			t.Errorf("prepareData again: %v", err)
		}
	}
}

func TestRunAllRunner(t *testing.T) {
	tests := []struct {
		name       string
		runner     string
		runtimeDir string
		wantCode   int
		wantStderr string
	}{
		{name: "an unknown runner", runner: "docker", runtimeDir: os.Getenv("XDG_RUNTIME_DIR"), wantCode: exitUsage, wantStderr: `unknown runner "docker"`},
		{name: "no user manager", runner: "systemd-user", runtimeDir: "", wantCode: exitError, wantStderr: "XDG_RUNTIME_DIR"},
		{name: "a relative runtime directory", runner: "systemd-user", runtimeDir: "run/user", wantCode: exitError, wantStderr: "XDG_RUNTIME_DIR"},
		// systemctl cat only reads; whatever the machine has, a unit that
		// reads this temporary directory's specs is not installed.
		{name: "no unit for this data directory", runner: "systemd-user", runtimeDir: t.TempDir(), wantCode: exitError, wantStderr: "cblstk-server@.service"},
		{name: "the system manager's unit", runner: "systemd", runtimeDir: "", wantCode: exitError, wantStderr: "cblstk-server@.service"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("XDG_RUNTIME_DIR", tt.runtimeDir)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			var stdout, stderr bytes.Buffer
			code := run(ctx, []string{"all", "-addr", "127.0.0.1:0", "-runner", tt.runner, "-data", t.TempDir()}, &stdout, &stderr)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d (stderr %q)", code, tt.wantCode, stderr.String())
			}
			checkOutput(t, "stderr", stderr.String(), tt.wantStderr)
		})
	}
}

func TestShutdownMessage(t *testing.T) {
	tests := map[runnerKind]string{
		runProcess:     "cblstk: stopping servers",
		runSystemd:     "cblstk: shutting down; servers keep running",
		runSystemdUser: "cblstk: shutting down; servers keep running",
	}
	for kind, want := range tests {
		if got := kind.shutdownMessage(); got != want {
			t.Errorf("runner %v: %q, want %q", kind, got, want)
		}
	}
}
