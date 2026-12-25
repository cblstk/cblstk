package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/node"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/internal/release"
	"git.h0stb3rry.org/cblstk/cblstk/internal/web"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		giveArgs   []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name:       "no args prints usage to stderr",
			giveArgs:   nil,
			wantCode:   2,
			wantStdout: "",
			wantStderr: "Usage: cblstk <command>",
		},
		{
			name:       "help prints usage to stdout",
			giveArgs:   []string{"help"},
			wantCode:   0,
			wantStdout: "Usage: cblstk <command>",
			wantStderr: "",
		},
		{
			name:       "-h prints usage to stdout",
			giveArgs:   []string{"-h"},
			wantCode:   0,
			wantStdout: "Usage: cblstk <command>",
			wantStderr: "",
		},
		{
			name:       "--help prints usage to stdout",
			giveArgs:   []string{"--help"},
			wantCode:   0,
			wantStdout: "Usage: cblstk <command>",
			wantStderr: "",
		},
		{
			name:       "unknown command",
			giveArgs:   []string{"frobnicate"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: `unknown command "frobnicate"`,
		},
		{
			name:       "version",
			giveArgs:   []string{"version"},
			wantCode:   0,
			wantStdout: "cblstk ",
			wantStderr: "",
		},
		{
			name:       "version rejects extra arguments",
			giveArgs:   []string{"version", "extra"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "version takes no arguments",
		},
		{
			name:       "version rejects unknown flags",
			giveArgs:   []string{"version", "-x"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "flag provided but not defined: -x",
		},
		{
			name:       "all refuses a non-loopback address",
			giveArgs:   []string{"all", "-addr", "0.0.0.0:8080"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "loopback",
		},
		{
			name:       "all refuses an http public URL",
			giveArgs:   []string{"all", "-public-url", "http://panel.example"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: `cblstk all: public URL "http://panel.example": must be https://`,
		},
		{
			name:       "all refuses a public URL with a path",
			giveArgs:   []string{"all", "-addr", "0.0.0.0:8080", "-public-url", "https://panel.example/cblstk"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "must be https://",
		},
		{
			name:       "all -h lists its flags",
			giveArgs:   []string{"all", "-h"},
			wantCode:   0,
			wantStdout: "",
			wantStderr: "-addr",
		},
		{
			name:       "all rejects extra arguments",
			giveArgs:   []string{"all", "extra"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "all takes no arguments",
		},
		{
			name:       "all rejects unknown flags",
			giveArgs:   []string{"all", "-x"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "flag provided but not defined: -x",
		},
		{
			name:       "all refuses a backup cap of 0",
			giveArgs:   []string{"all", "-backup-max-mb", "0"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "-backup-max-mb 0: want 1 to 1048576",
		},
		{
			name:       "all refuses a backup cap over 1 TiB",
			giveArgs:   []string{"all", "-backup-max-mb", "1048577"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "-backup-max-mb 1048577: want 1 to 1048576",
		},
		{
			name:       "all reports a port it cannot listen on",
			giveArgs:   []string{"all", "-addr", "127.0.0.1:99999"},
			wantCode:   1,
			wantStdout: "",
			wantStderr: "cblstk all: listen",
		},
		{
			name:       "panel is not implemented yet",
			giveArgs:   []string{"panel"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "cblstk panel: not implemented yet (M1)",
		},
		{
			name:       "node is not implemented yet",
			giveArgs:   []string{"node"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "cblstk node: not implemented yet (M1)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), tt.giveArgs, &stdout, &stderr)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			checkOutput(t, "stdout", stdout.String(), tt.wantStdout)
			checkOutput(t, "stderr", stderr.String(), tt.wantStderr)
		})
	}
}

// checkOutput requires got to be empty when want is empty, and to contain want otherwise.
func checkOutput(t *testing.T, stream, got, want string) {
	t.Helper()
	if want == "" {
		if got != "" {
			t.Errorf("%s = %q, want it empty", stream, got)
		}
		return
	}
	if !strings.Contains(got, want) {
		t.Errorf("%s = %q, want it to contain %q", stream, got, want)
	}
}

func TestCheckLoopback(t *testing.T) {
	tests := []struct {
		give    string
		wantErr bool
	}{
		{give: "127.0.0.1:8080", wantErr: false},
		{give: "127.0.0.2:8080", wantErr: false},
		{give: "[::1]:8080", wantErr: false},
		{give: "localhost:8080", wantErr: false},
		{give: ":8080", wantErr: true},
		{give: "0.0.0.0:8080", wantErr: true},
		{give: "[::]:8080", wantErr: true},
		{give: "192.168.1.5:8080", wantErr: true},
		{give: "example.com:80", wantErr: true},
		{give: "127.0.0.1", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.give, func(t *testing.T) {
			err := checkLoopback(tt.give)
			if gotErr := err != nil; gotErr != tt.wantErr {
				t.Errorf("checkLoopback(%q) = %v, want error: %t", tt.give, err, tt.wantErr)
			}
		})
	}
}

func TestCheckListen(t *testing.T) {
	public, err := web.ParsePublicURL("https://panel.example")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		giveAddr   string
		givePublic web.PublicURL
		wantErr    bool
	}{
		{giveAddr: "127.0.0.1:8080", wantErr: false},
		{giveAddr: "0.0.0.0:8080", wantErr: true},
		{giveAddr: "0.0.0.0:8080", givePublic: public, wantErr: false},
		{giveAddr: ":8080", givePublic: public, wantErr: false},
		{giveAddr: "127.0.0.1:8080", givePublic: public, wantErr: false},
		{giveAddr: "0.0.0.0", givePublic: public, wantErr: true}, // no port
		// A Unix socket is for the proxy, which passes the client's address.
		{giveAddr: "unix:/run/cblstk/panel.sock", givePublic: public, wantErr: false},
		{giveAddr: "unix:/run/cblstk/panel.sock", wantErr: true},
		{giveAddr: "unix:panel.sock", givePublic: public, wantErr: true},
		{giveAddr: "unix:/run/cblstk/../panel.sock", givePublic: public, wantErr: true},
		{giveAddr: "unix:", givePublic: public, wantErr: true},
	}
	for _, tt := range tests {
		err := checkListen(tt.giveAddr, tt.givePublic)
		if gotErr := err != nil; gotErr != tt.wantErr {
			t.Errorf("checkListen(%q, %q) = %v, want error: %t", tt.giveAddr, tt.givePublic, err, tt.wantErr)
		}
	}
}

func TestRunAllBehindProxy(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"all", "-addr", "127.0.0.1:0", "-public-url", "https://Panel.example/", "-data", t.TempDir()}, &stdout, &stderr)
	if code != exitOK {
		t.Errorf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr.String())
	}
	checkOutput(t, "stdout", stdout.String(), "behind https://panel.example")
	checkOutput(t, "stderr", stderr.String(), "")
}

func TestRunAllServesUntilCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // already canceled: all must listen, report the address, then shut down cleanly
	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"all", "-addr", "127.0.0.1:0", "-data", t.TempDir()}, &stdout, &stderr)
	if code != exitOK {
		t.Errorf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr.String())
	}
	checkOutput(t, "stdout", stdout.String(), "serving the panel on http://127.0.0.1:")
	checkOutput(t, "stdout", stdout.String(), "cblstk: stopping servers")
	checkOutput(t, "stderr", stderr.String(), "")
}

func TestParseAllTakesABackupCapFromOneMBToOneTiB(t *testing.T) {
	for _, mb := range []int{1, maxBackupMB} {
		cfg, code, ok := parseAll([]string{"-backup-max-mb", strconv.Itoa(mb)}, io.Discard)
		if !ok || cfg.backupMaxMB != mb {
			t.Errorf("parseAll(-backup-max-mb %d) = %d MB, exit %d, ok %t; want it taken", mb, cfg.backupMaxMB, code, ok)
		}
	}
}

func TestParseAllChecksForUpdatesUnlessToldNotTo(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want bool
	}{
		{want: true},
		{args: []string{"-update-check=true"}, want: true},
		{args: []string{"-update-check=false"}},
	} {
		if cfg, _, ok := parseAll(tt.args, io.Discard); !ok || cfg.updateCheck != tt.want {
			t.Errorf("parseAll(%q) checks for updates: %t (ok %t), want %t", tt.args, cfg.updateCheck, ok, tt.want)
		}
	}
	// Neither an empty CBLSTK_UPDATE_CHECK= nor a typo is taken for a yes.
	for _, arg := range []string{"-update-check=", "-update-check=flase"} {
		if _, code, ok := parseAll([]string{arg}, io.Discard); ok || code != exitUsage {
			t.Errorf("parseAll(%s) = exit %d, ok %t; want it refused", arg, code, ok)
		}
	}
}

func TestReleaseCheck(t *testing.T) {
	tests := []struct {
		name       string
		on         bool
		build      string
		kind       runnerKind
		wantAsks   bool
		wantSystem bool
	}{
		{name: "a release under systemd", on: true, build: "v0.7.3", kind: runSystemd, wantAsks: true, wantSystem: true},
		{name: "a release under systemd --user", on: true, build: "v0.7.3", kind: runSystemdUser, wantAsks: true},
		{name: "a release with plain children", on: true, build: "v0.7.3", kind: runProcess, wantAsks: true},
		{name: "switched off", build: "v0.7.3", kind: runSystemd},
		{name: "go run", on: true, build: "dev", kind: runSystemd},
		{name: "after a release", on: true, build: "v0.7.4-0.20261225143730-8e0fcf083873", kind: runSystemd},
		{name: "uncommitted changes", on: true, build: "v0.7.3+dirty", kind: runSystemd},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := releaseCheck(tt.on, tt.build, tt.kind)
			if asks := got.Source != nil; asks != tt.wantAsks || got.SystemInstall != tt.wantSystem {
				t.Errorf("asks: %t, system install: %t; want %t, %t", asks, got.SystemInstall, tt.wantAsks, tt.wantSystem)
			}
			if tt.wantAsks && got.Running.String() != tt.build {
				t.Errorf("running %s, want %s", got.Running, tt.build)
			}
		})
	}
}

// askedOnce is a panel.ReleaseSource that has v0.7.4, and calls done when
// it is asked.
type askedOnce struct{ done func() }

func (a askedOnce) Latest(context.Context) (release.Version, error) {
	defer a.done()
	return release.Parse("v0.7.4")
}

func TestServeAllWatchesReleases(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	running, err := release.Parse("v0.7.3")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	cfg := allConfig{data: t.TempDir(), kind: runProcess, backupMaxMB: node.DefaultBackupMaxMB}
	st, err := openStack(ctx, cfg, panel.ReleaseCheck{Source: askedOnce{done: cancel}, Running: running}, log)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := listen("127.0.0.1:0", "")
	if err != nil {
		t.Fatal(err)
	}
	if code := serveAll(ctx, ln, st, cfg, io.Discard, io.Discard, log); code != exitOK {
		t.Errorf("serveAll = %d", code)
	}
	if got, ok := st.panel.NewRelease(panel.CLI); !ok || got.Latest.String() != "v0.7.4" {
		t.Errorf("NewRelease = %v, %v; want v0.7.4", got, ok)
	}
}
