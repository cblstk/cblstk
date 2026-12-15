package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner/systemd"
)

func TestRunServerErrors(t *testing.T) {
	t.Setenv("STATE_DIRECTORY", "")
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
	}{
		{name: "no id", args: nil, wantCode: exitUsage, wantStderr: "-id must be"},
		{name: "id 0", args: []string{"-id", "0"}, wantCode: exitUsage, wantStderr: "-id must be"},
		{name: "negative id", args: []string{"-id", "-3"}, wantCode: exitUsage, wantStderr: "-id must be"},
		// A unit from before provision.sock.
		{name: "specs", args: []string{"-id", "1", "-specs", "/var/lib/cblstk/specs"}, wantCode: exitUsage, wantStderr: "-specs"},
		{name: "outside its unit", args: []string{"-id", "1"}, wantCode: exitError, wantStderr: "STATE_DIRECTORY"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, stderr := runCLI(t, append([]string{"run-server"}, tt.args...)...)
			if code != tt.wantCode || !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("exit %d, stderr %q; want %d and %q", code, stderr, tt.wantCode, tt.wantStderr)
			}
		})
	}
}

func TestRunServerRunsUntilCanceled(t *testing.T) {
	fakemc := filepath.Join(t.TempDir(), "fakemc")
	if out, err := exec.Command("go", "build", "-o", fakemc, "../../internal/runner/testdata/fakemc").CombinedOutput(); err != nil {
		t.Fatalf("build fakemc: %v\n%s", err, out)
	}
	template, world := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(template, "server.jar"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	spec := runner.Spec{ID: 4, Dir: template, JavaPath: fakemc, Jar: "server.jar", MemLimitMB: 512, Port: 25565}
	runtime, err := os.MkdirTemp("", "cblstk-run-") // short: a socket path has at most 108 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtime) })
	t.Setenv("STATE_DIRECTORY", world)
	t.Setenv("RUNTIME_DIRECTORY", runtime)
	t.Setenv("CBLSTK_NODE_USER", "")
	t.Setenv("NOTIFY_SOCKET", "")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	codes := make(chan int, 1)
	var stderr strings.Builder
	go func() {
		codes <- run(ctx, []string{"run-server", "-id", "4"}, &strings.Builder{}, &stderr)
	}()

	// As the node does: the spec and the template first, then the console.
	prov := dialWhenReady(t, filepath.Join(runtime, systemd.ProvisionName))
	if err := systemd.Provision(prov, spec); err != nil {
		t.Fatalf("Provision: %v; stderr %q", err, stderr.String())
	}
	_ = prov.Close()
	conn := dialWhenReady(t, filepath.Join(runtime, systemd.SocketName))
	defer conn.Close()
	readConsoleUntil(t, conn, "Done (")
	cancel()
	select {
	case code := <-codes:
		if code != exitOK {
			t.Errorf("run-server: exit %d, want %d; stderr %q", code, exitOK, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run-server did not exit after cancel")
	}
}

func dialWhenReady(t *testing.T, path string) net.Conn {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.Dial("unix", path)
		if err == nil {
			return conn
		}
		if time.Now().After(deadline) {
			t.Fatalf("console socket: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func readConsoleUntil(t *testing.T, conn net.Conn, want string) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var got strings.Builder
	buf := make([]byte, 4096)
	for !strings.Contains(got.String(), want) {
		n, err := conn.Read(buf)
		got.Write(buf[:n])
		if err != nil {
			t.Fatalf("console: %v; got %q", err, got.String())
		}
	}
}
