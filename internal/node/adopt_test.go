package node

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// detachable is a fake instance of a server that outlives the node.
type detachable struct {
	*fakeInstance
	detached  atomic.Bool
	detachErr error // returned by Detach, which then lets go of nothing
}

func newDetachable() *detachable { return &detachable{fakeInstance: newFakeInstance()} }

func (d *detachable) Detach() error {
	if d.detachErr != nil {
		return d.detachErr
	}
	d.detached.Store(true)
	d.exit(-1, runner.ErrDetached)
	return nil
}

// persistentRunner is a fake runner whose servers outlive the node.
type persistentRunner struct {
	fakeRunner
	running []runner.Adopted
	err     error
}

func (r *persistentRunner) Running(context.Context) ([]runner.Adopted, error) {
	return r.running, r.err
}

// openAdopting opens a node that takes back insts, by ID, and watches it.
func openAdopting(t *testing.T, insts map[int64]*detachable) (*Local, *persistentRunner, <-chan nodeapi.StateEvent) {
	t.Helper()
	r := &persistentRunner{}
	for id, inst := range insts {
		r.running = append(r.running, runner.Adopted{ID: id, Inst: inst})
	}
	n, err := Open(context.Background(), r, Options{Servers: t.TempDir(), Backups: t.TempDir()})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		for _, inst := range insts {
			inst.exit(0, nil)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, inst := range r.insts {
			inst.exit(0, nil)
		}
	})
	return n, r, n.Watch(ctx)
}

func TestOpenTakesBackRunningServers(t *testing.T) {
	ready, loading := newDetachable(), newDetachable()
	n, _, events := openAdopting(t, map[int64]*detachable{3: ready, 5: loading})
	ctx := context.Background()

	// Both are starting until their console shows the Done line, which a
	// running server's history holds.
	wantState(t, n, 3, nodeapi.StateStarting)
	wantState(t, n, 5, nodeapi.StateStarting)
	ready.emit("[00:00:00] Loading\n" + doneLine)
	wantEvent(t, events, 3, nodeapi.StateStarting, nodeapi.StateRunning)
	loading.emit("[00:00:00] Loading\n")
	wantState(t, n, 5, nodeapi.StateStarting)

	history, _, err := n.StreamConsole(ctx, 3)
	if err != nil || !strings.Contains(string(history), "Done (") {
		t.Errorf("StreamConsole(3) history %q, %v; want the Done line", history, err)
	}
	if err := n.SendCommand(ctx, 3, "say hi"); err != nil {
		t.Fatalf("SendCommand: %v", err)
	}
	ready.mu.Lock()
	commands := slices.Clone(ready.commands)
	ready.mu.Unlock()
	if !slices.Equal(commands, []string{"say hi"}) {
		t.Errorf("commands = %q", commands)
	}

	if err := n.StopServer(ctx, 5); err != nil {
		t.Fatalf("StopServer: %v", err)
	}
	wantEvent(t, events, 5, nodeapi.StateStarting, nodeapi.StateStopping)
	select {
	case <-loading.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the taken-back server was not stopped")
	}
	loading.exit(0, nil)
	wantEvent(t, events, 5, nodeapi.StateStopping, nodeapi.StateStopped)
}

func TestOpenReportsTheRunner(t *testing.T) {
	r := &persistentRunner{err: errors.New("Failed to connect to bus")}
	if _, err := Open(context.Background(), r, Options{Servers: t.TempDir(), Backups: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "bus") {
		t.Errorf("Open = %v, want the runner's error", err)
	}
}

func TestOpenWithAPlainRunnerRunsNothing(t *testing.T) {
	n, err := Open(context.Background(), &fakeRunner{}, Options{Servers: t.TempDir(), Backups: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := n.ListServers(context.Background()); len(list) != 0 {
		t.Errorf("ListServers = %+v, want none", list)
	}
}

func TestShutdownLeavesPersistentServersRunning(t *testing.T) {
	kept := newDetachable()
	n, r, events := openAdopting(t, map[int64]*detachable{4: kept})
	kept.emit(doneLine)
	wantEvent(t, events, 4, nodeapi.StateStarting, nodeapi.StateRunning)
	// A server whose instance can't detach is stopped, as before.
	plain := startRunning(t, n, &r.fakeRunner, events, 6)
	go func() {
		<-plain.stopped
		plain.exit(0, nil)
	}()

	if err := n.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	if !kept.detached.Load() {
		t.Error("the persistent server was not detached")
	}
	select {
	case <-kept.stopped:
		t.Error("the persistent server was stopped")
	default:
	}
	// Only the plain server changed state: stopping, then stopped.
	var got []nodeapi.StateEvent
	for ev := range events {
		got = append(got, ev)
	}
	if len(got) != 2 || got[0].ServerID != 6 || got[1].ServerID != 6 || got[1].To != nodeapi.StateStopped {
		t.Errorf("events after Shutdown = %+v, want server 6 stopping and stopped only", got)
	}
	wantState(t, n, 4, nodeapi.StateRunning)
}

func TestShutdownStopsAServerThatCannotBeLetGo(t *testing.T) {
	stuck := newDetachable()
	stuck.detachErr = errors.New("no")
	n, _, events := openAdopting(t, map[int64]*detachable{4: stuck})
	stuck.emit(doneLine)
	wantEvent(t, events, 4, nodeapi.StateStarting, nodeapi.StateRunning)
	go func() {
		<-stuck.stopped
		stuck.exit(0, nil)
	}()
	if err := n.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	wantEvent(t, events, 4, nodeapi.StateRunning, nodeapi.StateStopping)
	wantEvent(t, events, 4, nodeapi.StateStopping, nodeapi.StateStopped)
}
