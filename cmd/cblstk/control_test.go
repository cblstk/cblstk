package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/control"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// TestAllServesControl runs cblstk all over the socket a crashed one left,
// and asks it something through its own.
func TestAllServesControl(t *testing.T) {
	data := t.TempDir()
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: control.SocketPath(data), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"all", "-addr", "127.0.0.1:0", "-data", data}, &stdout, &stderr) }()

	client := control.NewClient(data)
	deadline := time.Now().Add(20 * time.Second)
	for err = control.ErrNotRunning; errors.Is(err, control.ErrNotRunning) && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		err = client.Delete(t.Context(), 9, "demo")
	}
	if err == nil || err.Error() != panel.ErrNotFound.Error() {
		t.Errorf("deleting no server = %v, want the panel's answer", err)
	}
	info, err := os.Stat(control.SocketPath(data))
	if err != nil || info.Mode() != fs.ModeSocket|0o600 {
		t.Errorf("socket: %v, %v; want mode 0600", info, err)
	}
	cancel()
	if code := <-done; code != exitOK || strings.Contains(stderr.String(), "ERROR") {
		t.Errorf("all: exit %d, stderr %q", code, stderr.String())
	}
	if _, err := os.Lstat(control.SocketPath(data)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("socket after a clean stop: %v, want none", err)
	}
}

// TestAllRefusesAFileAtTheSocket checks that nothing but a stale socket is
// ever replaced.
func TestAllRefusesAFileAtTheSocket(t *testing.T) {
	data := t.TempDir()
	if err := os.WriteFile(control.SocketPath(data), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runCLI(t, "all", "-addr", "127.0.0.1:0", "-data", data)
	if code != exitError || !strings.Contains(stderr, "not a socket") {
		t.Errorf("all: exit %d, stderr %q; want it refused", code, stderr)
	}
	if got, err := os.ReadFile(control.SocketPath(data)); err != nil || string(got) != "mine" {
		t.Errorf("the file = %q, %v; want it untouched", got, err)
	}
}
