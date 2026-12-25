package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner/systemd"
)

func TestRunFilesErrors(t *testing.T) {
	t.Setenv("STATE_DIRECTORY", "")
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
	}{
		{name: "no id", args: nil, wantCode: exitUsage, wantStderr: "-id must be"},
		{name: "id 0", args: []string{"-id", "0"}, wantCode: exitUsage, wantStderr: "-id must be"},
		{name: "an unknown flag", args: []string{"-id", "1", "-world", "/"}, wantCode: exitUsage, wantStderr: "-world"},
		{name: "outside its unit", args: []string{"-id", "1"}, wantCode: exitError, wantStderr: "STATE_DIRECTORY"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, stderr := runCLI(t, append([]string{"run-files"}, tt.args...)...)
			if code != tt.wantCode || !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("exit %d, stderr %q; want %d and %q", code, stderr, tt.wantCode, tt.wantStderr)
			}
		})
	}
}

// startRunFiles runs a built cblstk run-files -id 2 on world, as its unit
// does, and returns the runtime directory and the command. It runs in a
// child process because run-files makes its process non-dumpable.
func startRunFiles(t *testing.T, world string) (string, *exec.Cmd, *strings.Builder) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "cblstk")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build cblstk: %v\n%s", err, out)
	}
	runtime, err := os.MkdirTemp("", "cblstk-files-") // short: a socket path has at most 108 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtime) })
	cmd := exec.Command(bin, "run-files", "-id", "2")
	cmd.Env = append(os.Environ(), "STATE_DIRECTORY="+world, "RUNTIME_DIRECTORY="+runtime, "CBLSTK_NODE_USER=", "NOTIFY_SOCKET=")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return runtime, cmd, &stderr
}

// backupNames reads the backup r holds and returns its entries' names.
func backupNames(t *testing.T, r io.Reader) []string {
	t.Helper()
	gz, err := gzip.NewReader(r)
	if err != nil {
		t.Fatalf("the backup: %v", err)
	}
	tr := tar.NewReader(gz)
	var names []string
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatalf("the backup: %v", err)
		}
		names = append(names, hdr.Name)
	}
}

func TestRunFilesPacksTheWorld(t *testing.T) {
	world := t.TempDir()
	if err := os.WriteFile(filepath.Join(world, "level.dat"), []byte("level"), 0o644); err != nil {
		t.Fatal(err)
	}
	runtime, cmd, stderr := startRunFiles(t, world)

	// As the node does: read the greeting, ask for a pack, read to the end.
	conn := dialWhenReady(t, filepath.Join(runtime, systemd.FilesName))
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	greeting := make([]byte, len("cblstk-files 4\n"))
	if _, err := io.ReadFull(conn, greeting); err != nil || string(greeting) != "cblstk-files 4\n" {
		t.Fatalf("greeting %q, %v", greeting, err)
	}
	if _, err := io.WriteString(conn, "pack\n"); err != nil {
		t.Fatal(err)
	}
	names := backupNames(t, conn)

	if err := cmd.Wait(); err != nil {
		t.Errorf("run-files: %v; stderr %q", err, stderr.String())
	}
	if !slices.Equal(names, []string{"level.dat"}) {
		t.Errorf("backup entries = %q, want level.dat", names)
	}
}

func TestRunFilesExitsOneWhenTheRequestFails(t *testing.T) {
	runtime, cmd, stderr := startRunFiles(t, t.TempDir())

	conn := dialWhenReady(t, filepath.Join(runtime, systemd.FilesName))
	defer conn.Close()
	if _, err := io.WriteString(conn, "restore\nnot a backup"); err != nil {
		t.Fatal(err)
	}
	_ = conn.(interface{ CloseWrite() error }).CloseWrite()

	err := cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != exitError {
		t.Errorf("run-files: %v, want exit %d", err, exitError)
	}
	if !strings.Contains(stderr.String(), "cblstk run-files:") {
		t.Errorf("stderr %q, want the cause", stderr.String())
	}
}
