package systemd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// newFilesHelper returns a files helper on a world holding files, which
// accepts this test's user.
func newFilesHelper(t *testing.T, files map[string]string) *FilesHelper {
	t.Helper()
	h := &FilesHelper{
		Unit: Unit{ID: 1, World: t.TempDir(), Runtime: socketDir(t), NodeUID: os.Getuid()},
		Log:  slog.New(slog.DiscardHandler),
	}
	writeFiles(t, h.World, files)
	return h
}

// runningHelper is a files helper running in the background.
type runningHelper struct {
	cancel context.CancelFunc
	done   chan error
}

func runHelper(t *testing.T, h *FilesHelper) *runningHelper {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r := &runningHelper{cancel: cancel, done: make(chan error, 1)}
	go func() { r.done <- h.Run(ctx) }()
	t.Cleanup(func() { cancel(); _ = r.wait(t) })
	return r
}

// wait returns what Run returned, at most waitTimeout later.
func (r *runningHelper) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		r.done <- err // for the cleanup
		return err
	case <-time.After(waitTimeout):
		t.Fatal("timed out waiting for the files helper to return")
		return nil
	}
}

func filesConn(t *testing.T, h *FilesHelper) *net.UnixConn {
	t.Helper()
	return dialWhenUp(t, filepath.Join(h.Runtime, FilesName)).(*net.UnixConn)
}

func TestFilesHelperPacks(t *testing.T) {
	h := newFilesHelper(t, map[string]string{jar: "jar", "world/level.dat": "level", "world/session.lock": "lock"})
	r := runHelper(t, h)
	var backup bytes.Buffer

	if err := packFiles(filesConn(t, h), &backup); err != nil {
		t.Fatalf("packFiles: %v", err)
	}

	if err := r.wait(t); err != nil {
		t.Fatalf("Run: %v", err)
	}
	restored := t.TempDir()
	if err := world.Restore(&backup, openRoot(t, restored)); err != nil {
		t.Fatalf("the backup does not restore: %v", err)
	}
	wantTree(t, restored, map[string]string{jar: "jar", "world/level.dat": "level", templateMarker: ""})
	if _, err := os.Lstat(filepath.Join(h.Runtime, FilesName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("files.sock after the request: %v, want it gone", err)
	}
}

// packed returns files as a backup.
func packed(t *testing.T, files map[string]string) *bytes.Buffer {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	var b bytes.Buffer
	if err := world.Pack(openRoot(t, dir), &b, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	return &b
}

func TestFilesHelperRestores(t *testing.T) {
	h := newFilesHelper(t, map[string]string{jar: "jar", "world/level.dat": "played since", "added-since.txt": ""})
	r := runHelper(t, h)
	backup := packed(t, map[string]string{jar: "jar", "world/level.dat": "backed up"})

	if err := restoreFiles(filesConn(t, h), backup); err != nil {
		t.Fatalf("restoreFiles: %v", err)
	}

	if err := r.wait(t); err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantTree(t, h.World, map[string]string{jar: "jar", "world/level.dat": "backed up", templateMarker: ""})
}

func TestFilesHelperFailsABadRestore(t *testing.T) {
	h := newFilesHelper(t, map[string]string{jar: "jar"})
	r := runHelper(t, h)

	// The node may see the helper close early, or nothing wrong at all:
	// only the unit's exit status, which Run's error becomes, decides.
	_ = restoreFiles(filesConn(t, h), strings.NewReader("not a backup"))

	if err := r.wait(t); err == nil {
		t.Error("Run: no error, want the restore's")
	}
	if _, err := os.Lstat(filepath.Join(h.World, templateMarker)); err == nil {
		t.Error("a failed restore left the marker")
	}
}

func TestFilesHelperRefusesAnUnknownRequest(t *testing.T) {
	h := newFilesHelper(t, map[string]string{jar: "jar"})
	r := runHelper(t, h)
	conn := filesConn(t, h)

	if got := readUntil(t, conn, "\n"); got != filesGreeting {
		t.Errorf("greeting = %q, want %q", got, filesGreeting)
	}
	send(t, conn, "delete\n")

	if err := r.wait(t); err == nil {
		t.Error("Run: no error for an unknown request")
	}
	wantTree(t, h.World, map[string]string{jar: "jar"})
}

func TestFilesHelperRefusesOtherUsers(t *testing.T) {
	h := newFilesHelper(t, map[string]string{jar: "jar"})
	h.NodeUID = os.Getuid() + 1
	r := runHelper(t, h)

	// A peer that is not the node gets nothing, not even the greeting, and
	// the helper goes on waiting for the node.
	for range 2 {
		if got := readToEOF(t, filesConn(t, h)); got != "" {
			t.Errorf("a peer with another UID read %q, want nothing", got)
		}
	}
	r.cancel()
	if err := r.wait(t); !errors.Is(err, context.Canceled) {
		t.Errorf("Run: %v, want context.Canceled", err)
	}
}

func TestFilesHelperStopsWhenCanceled(t *testing.T) {
	h := newFilesHelper(t, map[string]string{jar: "jar"})
	r := runHelper(t, h)
	path := filepath.Join(h.Runtime, FilesName)
	waitForSocket(t, path)

	r.cancel()

	if err := r.wait(t); !errors.Is(err, context.Canceled) {
		t.Errorf("Run: %v, want context.Canceled", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("files.sock after the stop: %v, want it gone", err)
	}
}

func TestFilesHelperStopsWhenCanceledMidRequest(t *testing.T) {
	h := newFilesHelper(t, map[string]string{jar: "jar"})
	r := runHelper(t, h)
	conn := filesConn(t, h)
	readUntil(t, conn, "\n")

	r.cancel()

	if err := r.wait(t); !errors.Is(err, context.Canceled) {
		t.Errorf("Run: %v, want context.Canceled", err)
	}
}

func TestFilesHelperTellsSystemdItIsReady(t *testing.T) {
	addr := filepath.Join(socketDir(t), "notify")
	notify, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: addr, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = notify.Close() }()
	h := newFilesHelper(t, map[string]string{jar: "jar"})
	h.Notify = addr
	runHelper(t, h)

	_ = notify.SetReadDeadline(time.Now().Add(waitTimeout))
	buf := make([]byte, 256)
	n, err := notify.Read(buf)
	if err != nil || string(buf[:n]) != "READY=1" {
		t.Errorf("notify socket got %q, %v; want READY=1", buf[:n], err)
	}
}

func TestFilesHelperRunsWhenSystemdCannotBeTold(t *testing.T) {
	h := newFilesHelper(t, map[string]string{jar: "jar"})
	h.Notify = filepath.Join(socketDir(t), "no-notify")
	var log logs
	h.Log = log.logger()
	r := runHelper(t, h)

	if err := packFiles(filesConn(t, h), io.Discard); err != nil {
		t.Fatalf("packFiles: %v", err)
	}

	if err := r.wait(t); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := log.String(); !strings.Contains(got, "level=WARN") || !strings.Contains(got, "no-notify") {
		t.Errorf("logs = %q, want the failed notify as a warning", got)
	}
}

func TestFilesHelperRefusesAWorldThatIsNoDirectory(t *testing.T) {
	h := newFilesHelper(t, nil)
	h.World = filepath.Join(h.World, "missing")

	if err := h.Run(t.Context()); err == nil {
		t.Error("Run: no error for a missing world")
	}
}

// fakeHelper serves one connection on a socket: it sends greeting and
// closes it.
func fakeHelper(t *testing.T, greeting string) *net.UnixConn {
	t.Helper()
	path := filepath.Join(socketDir(t), FilesName)
	ln, err := listenSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.WriteString(conn, greeting)
	}()
	return dialWhenUp(t, path).(*net.UnixConn)
}

func TestFilesClientRefusesAnotherVersion(t *testing.T) {
	tests := []struct {
		name     string
		greeting string
	}{
		{name: "an older version", greeting: "cblstk-files 3\n"},
		{name: "a newer version", greeting: "cblstk-files 5\n"},
		{name: "no greeting", greeting: ""},
		{name: "a long line", greeting: strings.Repeat("x", 100)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := packFiles(fakeHelper(t, tt.greeting), io.Discard); err == nil {
				t.Error("packFiles: no error")
			}
			if err := restoreFiles(fakeHelper(t, tt.greeting), strings.NewReader("backup")); err == nil {
				t.Error("restoreFiles: no error")
			}
		})
	}
}

// TestUndumpable runs itself in a child process, so the test binary
// itself stays dumpable.
func TestUndumpable(t *testing.T) {
	if os.Getenv("CBLSTK_TEST_UNDUMPABLE") == "1" {
		if err := Undumpable(); err != nil {
			fmt.Fprintln(os.Stderr, "Undumpable:", err)
			os.Exit(2)
		}
		dumpable, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, syscall.PR_GET_DUMPABLE, 0, 0)
		if errno != 0 || dumpable != 0 {
			fmt.Fprintf(os.Stderr, "dumpable = %d (errno %d), want 0\n", dumpable, errno)
			os.Exit(3)
		}
		os.Exit(0)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestUndumpable$")
	child.Env = append(os.Environ(), "CBLSTK_TEST_UNDUMPABLE=1")
	if out, err := child.CombinedOutput(); err != nil {
		t.Errorf("the child: %v\n%s", err, out)
	}
}
