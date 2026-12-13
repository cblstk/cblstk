package main

import (
	"bytes"
	"context"
	"io/fs"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// ownGroup is the name of this process's group, which it may give a file.
func ownGroup(t *testing.T) (string, int) {
	t.Helper()
	g, err := user.LookupGroupId(strconv.Itoa(os.Getgid()))
	if err != nil {
		t.Skipf("no name for group %d: %v", os.Getgid(), err)
	}
	return g.Name, os.Getgid()
}

func TestListenSocket(t *testing.T) {
	group, gid := ownGroup(t)
	tests := []struct {
		name     string
		group    string
		existing func(t *testing.T, path string) // what is at path before
		wantMode fs.FileMode
		wantGID  int
		wantErr  string
	}{
		{name: "the proxy's group", group: group, wantMode: 0o660, wantGID: gid},
		{name: "no group: cblstk only", wantMode: 0o600, wantGID: os.Getgid()},
		{
			name: "a stale socket is replaced", group: group, wantMode: 0o660, wantGID: gid,
			existing: func(t *testing.T, path string) {
				ln, err := net.Listen("unix", path)
				if err != nil {
					t.Fatal(err)
				}
				ln.(*net.UnixListener).SetUnlinkOnClose(false)
				_ = ln.Close()
			},
		},
		{
			name: "anything else is left alone", group: group, wantErr: "not a socket",
			existing: func(t *testing.T, path string) {
				if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{name: "an unknown group", group: "no-such-group-cblstk", wantErr: "no-such-group-cblstk"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(socketDir(t), "panel.sock")
			if tt.existing != nil {
				tt.existing(t, path)
			}
			ln, err := listen("unix:"+path, tt.group)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("listen = %v, want an error about %q", err, tt.wantErr)
				}
				if data, err := os.ReadFile(path); tt.existing != nil && (err != nil || string(data) != "keep") {
					t.Errorf("the file at the socket's path changed: %q, %v", data, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			info, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Type() != fs.ModeSocket || info.Mode().Perm() != tt.wantMode || int(info.Sys().(*syscall.Stat_t).Gid) != tt.wantGID {
				t.Errorf("socket %v, group %d; want mode %v, group %d", info.Mode(), info.Sys().(*syscall.Stat_t).Gid, tt.wantMode, tt.wantGID)
			}
			conn, err := net.Dial("unix", path)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			_ = conn.Close()
			_ = ln.Close()
			if _, err := os.Lstat(path); err == nil {
				t.Error("the socket outlived its listener")
			}
		})
	}
}

func TestSocketGroupNeedsASocket(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"all", "-addr", "127.0.0.1:0", "-socket-group", "caddy", "-data", t.TempDir()}, &stdout, &stderr)
	if code != exitUsage {
		t.Errorf("exit code = %d, want %d", code, exitUsage)
	}
	checkOutput(t, "stderr", stderr.String(), "-socket-group")
}

func TestRunAllOnSocket(t *testing.T) {
	path := filepath.Join(socketDir(t), "panel.sock")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"all", "-addr", "unix:" + path, "-public-url", "https://panel.example", "-data", t.TempDir()}, &stdout, &stderr)
	if code != exitOK {
		t.Errorf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr.String())
	}
	checkOutput(t, "stdout", stdout.String(), "serving the panel on unix:"+path+" behind https://panel.example")
	checkOutput(t, "stderr", stderr.String(), "")
}

// socketDir is a short temporary directory: a socket's path must fit in
// 108 bytes, which t.TempDir's long names can break.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cblstk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
