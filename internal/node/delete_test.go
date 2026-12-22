package node

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// newDeleteFixture is a node with server 1's directory and one backup of it,
// and server 2's beside them.
func newDeleteFixture(t *testing.T, cfg config) *installFixture {
	t.Helper()
	f := newInstallFixture(t, cfg, serve(""))
	for _, dir := range []string{f.srv.Dir, filepath.Join(f.cfg.servers, "2"), filepath.Join(f.cfg.backups, "2")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	backUp(t, f.Local, f.r, 1, "world")
	return f
}

// wantGone checks that the node has nothing left of server 1, and all of
// server 2.
func wantGone(t *testing.T, f *installFixture) {
	t.Helper()
	for _, gone := range []string{f.srv.Dir, f.backupDir(1)} {
		if _, err := os.Lstat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v, want it gone", gone, err)
		}
	}
	for _, kept := range []string{filepath.Join(f.cfg.servers, "2", "file"), filepath.Join(f.backupDir(2), "file")} {
		if _, err := os.Lstat(kept); err != nil {
			t.Errorf("another server's %s: %v, want it kept", kept, err)
		}
	}
	if list, _ := f.ListServers(t.Context()); len(list) != 0 {
		t.Errorf("the node still knows %+v", list)
	}
	if b := backups(t, f.Local, 1); len(b.List) != 0 || b.Last != (nodeapi.LastTask{}) {
		t.Errorf("backups = %+v, want nothing of the deleted server", b)
	}
}

func TestDeleteServer(t *testing.T) {
	f := newDeleteFixture(t, config{})

	for range 2 { // again after a delete the panel could not finish
		if err := f.DeleteServer(t.Context(), f.srv); err != nil {
			t.Fatalf("DeleteServer: %v", err)
		}
		wantGone(t, f)
	}

	if got := f.r.removes; len(got) != 2 || got[0].ID != 1 || got[0].Dir != f.srv.Dir {
		t.Errorf("the runner removed %+v, want server 1's world", got)
	}
}

func TestDeleteServerThatSleepsLetsItsPortGo(t *testing.T) {
	p := &ports{}
	t.Cleanup(p.closeAll)
	f := newDeleteFixture(t, config{listen: p.listen})
	addr := putToSleep(t, f.Local, f.events, p, 1)

	if err := f.DeleteServer(t.Context(), f.srv); err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}

	wantEvent(t, f.events, 1, nodeapi.StateSleeping, nodeapi.StateStopped)
	wantNoListener(t, addr)
	wantGone(t, f)
}

func TestDeleteServerRefuses(t *testing.T) {
	f := newDeleteFixture(t, config{})
	if err := f.StartServer(t.Context(), f.srv); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, f.events, 1, nodeapi.StateStopped, nodeapi.StateStarting)
	if err := f.DeleteServer(t.Context(), f.srv); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("DeleteServer while starting = %v, want ErrBusy", err)
	}
	f.r.last().emit(doneLine)
	wantEvent(t, f.events, 1, nodeapi.StateStarting, nodeapi.StateRunning)
	if err := f.DeleteServer(t.Context(), f.srv); !errors.Is(err, nodeapi.ErrRunning) {
		t.Errorf("DeleteServer while running = %v, want ErrRunning", err)
	}
	f.r.last().exit(1, nil)
	wantEvent(t, f.events, 1, nodeapi.StateRunning, nodeapi.StateCrashed)

	// Nothing goes when its directory is not one the node may remove.
	outside := f.srv
	outside.Dir = t.TempDir()
	if err := f.DeleteServer(t.Context(), outside); err == nil {
		t.Error("DeleteServer with a directory outside: no error")
	}
	if len(f.r.removes) != 0 || len(files(t, f.srv.Dir)) == 0 || len(files(t, f.backupDir(1))) == 0 {
		t.Error("a refused delete removed something")
	}

	if err := f.DeleteServer(t.Context(), f.srv); err != nil {
		t.Errorf("DeleteServer of a crashed server: %v", err)
	}
	if err := f.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteServer(t.Context(), f.srv); !errors.Is(err, ErrClosed) {
		t.Errorf("DeleteServer after Shutdown = %v, want ErrClosed", err)
	}
}

func TestDeleteServerNeedsARunnerWithWorlds(t *testing.T) {
	n, err := open(t.Context(), startOnly{&fakeRunner{}}, config{numCPU: 1, ping: noPing, backups: t.TempDir(), servers: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	s := testServer(1)
	s.Dir = filepath.Join(n.cfg.servers, "1")
	if err := n.DeleteServer(t.Context(), s); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("DeleteServer = %v, want ErrUnsupported", err)
	}
}

func TestADeleteThatFailsCanBeTriedAgain(t *testing.T) {
	f := newDeleteFixture(t, config{})
	f.r.setErr(errors.New("systemctl clean: denied"))

	if err := f.DeleteServer(t.Context(), f.srv); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("DeleteServer = %v, want the runner's error", err)
	}

	if len(files(t, f.backupDir(1))) != 1 {
		t.Error("the backups went before the world did")
	}
	f.r.setErr(nil)
	if err := f.DeleteServer(t.Context(), f.srv); err != nil {
		t.Fatalf("DeleteServer again: %v", err)
	}
	wantGone(t, f)
}

// TestADeleteKeepsTheServerBusy: a large world takes a while to go, and the
// rest of the node works meanwhile.
func TestADeleteKeepsTheServerBusy(t *testing.T) {
	f := newDeleteFixture(t, config{})
	release := f.r.holdWorlds()
	deleted := make(chan error, 1)
	go func() { deleted <- f.DeleteServer(t.Context(), f.srv) }()
	deadline := time.Now().Add(5 * time.Second)
	for backups(t, f.Local, 1).Task != nodeapi.TaskDelete {
		if time.Now().After(deadline) {
			t.Fatal("the delete never showed as the server's task")
		}
		time.Sleep(5 * time.Millisecond)
	}

	if err := f.StartServer(t.Context(), f.srv); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("StartServer = %v, want ErrBusy", err)
	}
	if err := f.DeleteServer(t.Context(), f.srv); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("a second DeleteServer = %v, want ErrBusy", err)
	}
	other := testServer(2)
	if err := f.StartServer(t.Context(), other); err != nil {
		t.Errorf("StartServer of another server: %v", err)
	}
	f.r.last().exit(0, nil)

	// A shutdown waits for it.
	down := make(chan error, 1)
	go func() { down <- f.Shutdown(t.Context()) }()
	select {
	case err := <-down:
		t.Errorf("Shutdown returned %v before the delete ended", err)
	case <-time.After(50 * time.Millisecond):
	}
	release()
	if err := <-deleted; err != nil {
		t.Errorf("DeleteServer: %v", err)
	}
	if err := <-down; err != nil {
		t.Errorf("Shutdown: %v", err)
	}
}
