package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// File keeps what it was asked and the content it got, and answers a list
// or a read with r.world. It waits for r.hold, as Pack does.
func (r *fakeRunner) File(ctx context.Context, s runner.Spec, req world.Request, content io.Reader, open nodeapi.FileSink) error {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	answer, hold, err := r.world, r.hold, r.packErr
	r.mu.Unlock()
	if err := errors.Join(waitHold(ctx, hold), err); err != nil {
		return err
	}
	if r.real != nil {
		return r.real.File(ctx, s, req, content, open)
	}
	if req.Reads() {
		w, err := open(int64(len(answer)))
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, answer)
		return err
	}
	if req.Op == world.OpWrite {
		data, err := io.ReadAll(content)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.written = string(data)
		return err
	}
	return nil
}

type worldRequest = world.Request

func (r *fakeRunner) requestCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func filePath(t *testing.T, s string) nodeapi.FilePath {
	t.Helper()
	p, err := nodeapi.ParseFilePath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func discard(int64) (io.Writer, error) { return io.Discard, nil }

func TestFileMethods(t *testing.T) {
	n, r, _ := newTestNode(t)
	ctx := t.Context()
	s := testServer(1)
	a, b := filePath(t, "mods/a.jar"), filePath(t, "mods/b.jar")
	rule := nodeapi.WriteRule{Replace: true}
	want := nodeapi.FileList{Entries: []nodeapi.FileEntry{{Name: "a.jar", Kind: nodeapi.KindFile, Size: 3}}, More: true}
	listed, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	r.setWorld(string(listed), nil)

	got, err := n.ListFiles(ctx, s, filePath(t, "mods"))
	if err != nil || len(got.Entries) != 1 || got.Entries[0] != want.Entries[0] || !got.More {
		t.Errorf("ListFiles = %+v, %v; want %+v", got, err, want)
	}
	r.setWorld("content", nil)
	var out strings.Builder
	if err := n.ReadFile(ctx, s, a, func(int64) (io.Writer, error) { return &out, nil }); err != nil || out.String() != "content" {
		t.Errorf("ReadFile = %q, %v", out.String(), err)
	}
	r.setWorld(`[{"Name": "a.jar", "Size": 3, "SHA512": "ab"}]`, nil)
	if got, err := n.SumFiles(ctx, s, filePath(t, "mods")); err != nil || len(got) != 1 || got[0] != (nodeapi.FileSum{Name: "a.jar", Size: 3, SHA512: "ab"}) {
		t.Errorf("SumFiles = %+v, %v", got, err)
	}
	if err := n.WriteFile(ctx, s, a, rule, strings.NewReader("new")); err != nil || r.written != "new" {
		t.Errorf("WriteFile wrote %q, %v", r.written, err)
	}
	if err := n.MakeDir(ctx, s, a); err != nil {
		t.Errorf("MakeDir: %v", err)
	}
	if err := n.MoveFile(ctx, s, a, b); err != nil {
		t.Errorf("MoveFile: %v", err)
	}
	if err := n.RemoveFile(ctx, s, b); err != nil {
		t.Errorf("RemoveFile: %v", err)
	}

	wantRequests := []world.Request{
		{Op: world.OpList, Path: filePath(t, "mods")}, {Op: world.OpRead, Path: a},
		{Op: world.OpSums, Path: filePath(t, "mods")},
		{Op: world.OpWrite, Path: a, Rule: rule}, {Op: world.OpMakeDir, Path: a},
		{Op: world.OpMove, Path: a, To: b}, {Op: world.OpRemove, Path: b},
	}
	if len(r.requests) != len(wantRequests) {
		t.Fatalf("requests = %+v, want %+v", r.requests, wantRequests)
	}
	for i, want := range wantRequests {
		if r.requests[i] != want {
			t.Errorf("request %d = %+v, want %+v", i, r.requests[i], want)
		}
	}
	// Looking at a server's files says nothing about its state.
	if list, err := n.ListServers(ctx); err != nil || len(list) != 0 {
		t.Errorf("ListServers = %+v, %v; want none", list, err)
	}
}

func TestFileErrorsReachTheCaller(t *testing.T) {
	n, r, _ := newTestNode(t)
	r.setWorld("", nodeapi.ErrNoFile)
	if _, err := n.ListFiles(t.Context(), testServer(1), nodeapi.FilePath{}); !errors.Is(err, nodeapi.ErrNoFile) {
		t.Errorf("ListFiles: %v, want ErrNoFile", err)
	}
	r.setWorld("not a list", nil)
	if _, err := n.ListFiles(t.Context(), testServer(1), nodeapi.FilePath{}); err == nil {
		t.Error("ListFiles: no error for an answer that is no list")
	}
}

func TestFilesByState(t *testing.T) {
	n, r, events := newTestNode(t)
	ctx := t.Context()
	s := testServer(1)
	p := filePath(t, "config/a.toml")
	if err := n.StartServer(ctx, s); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 1, nodeapi.StateStopped, nodeapi.StateStarting)

	if err := n.MakeDir(ctx, s, p); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("a change while it starts: %v, want ErrBusy", err)
	}
	if err := n.ReadFile(ctx, s, p, discard); err != nil {
		t.Errorf("a read while it starts: %v", err)
	}
	r.last().emit(doneLine)
	wantEvent(t, events, 1, nodeapi.StateStarting, nodeapi.StateRunning)
	if err := n.MakeDir(ctx, s, p); err != nil {
		t.Errorf("a change while it runs: %v", err)
	}
	if got := r.requests[len(r.requests)-1]; !got.Running {
		t.Errorf("request = %+v, want it to say the server runs", got)
	}
}

// inBackground runs f, and waits until it has asked the runner for a file.
func inBackground(t *testing.T, r *fakeRunner, f func() error) (done chan error) {
	t.Helper()
	before := r.requestCount()
	done = make(chan error, 1)
	go func() { done <- f() }()
	for deadline := time.Now().Add(5 * time.Second); r.requestCount() == before; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the file request never came")
		}
	}
	return done
}

func TestAChangeHoldsTheServer(t *testing.T) {
	n, r, _ := newTestNode(t)
	ctx := t.Context()
	s := testServer(1)
	release := r.holdWorlds()
	done := inBackground(t, r, func() error { return n.MakeDir(ctx, s, filePath(t, "x")) })

	if err := n.StartServer(ctx, s); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("a start during a change: %v, want ErrBusy", err)
	}
	if err := n.Backup(ctx, s, nodeapi.BackupManual); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("a backup during a change: %v, want ErrBusy", err)
	}
	release()
	if err := <-done; err != nil {
		t.Fatalf("MakeDir: %v", err)
	}
	if err := n.StartServer(ctx, s); err != nil {
		t.Errorf("a start once it is over: %v", err)
	}
}

func TestAReadHoldsTasksNotStarts(t *testing.T) {
	n, r, _ := newTestNode(t)
	ctx := t.Context()
	s := testServer(1)
	release := r.holdWorlds()
	done := inBackground(t, r, func() error { return n.ReadFile(ctx, s, filePath(t, "x"), discard) })

	if err := n.RestoreBackup(ctx, s, nodeapi.NewBackupName(time.Now(), nodeapi.BackupManual)); err == nil {
		t.Error("a restore of no backup worked")
	}
	if err := n.Backup(ctx, s, nodeapi.BackupManual); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("a backup during a download: %v, want ErrBusy", err)
	}
	if err := n.DeleteServer(ctx, s); err == nil {
		t.Error("the server was deleted during a download")
	}
	if err := n.StartServer(ctx, s); err != nil {
		t.Errorf("a start during a download: %v", err)
	}
	release()
	if err := <-done; err != nil {
		t.Errorf("ReadFile: %v", err)
	}
}

func TestATaskHoldsFiles(t *testing.T) {
	n, r, _ := newTestNode(t)
	release := r.holdWorlds()
	if err := n.Backup(t.Context(), testServer(1), nodeapi.BackupManual); err != nil {
		t.Fatal(err)
	}
	if _, err := n.ListFiles(t.Context(), testServer(1), nodeapi.FilePath{}); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("a list during a backup: %v, want ErrBusy", err)
	}
	release()
	waitTask(t, n, 1)
}

// TestFileRequestsTakeTurns: the second waits for the first, for a while.
func TestFileRequestsTakeTurns(t *testing.T) {
	backups := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		n, r, _ := newTestNodeWith(t, config{numCPU: 1, ping: noPing, backups: backups})
		s := testServer(1)
		release := r.holdWorlds()
		first, second, other := make(chan error, 1), make(chan error, 1), make(chan error, 1)
		go func() { first <- n.MakeDir(t.Context(), s, filePath(t, "a")) }()
		synctest.Wait()
		go func() { second <- n.MakeDir(t.Context(), s, filePath(t, "b")) }()
		go func() { other <- n.MakeDir(t.Context(), testServer(2), filePath(t, "c")) }()
		synctest.Wait()
		if got := r.requestCount(); got != 2 {
			t.Errorf("%d requests at once, want one for each server", got)
		}

		began := time.Now()
		if err := n.MakeDir(t.Context(), s, filePath(t, "d")); !errors.Is(err, nodeapi.ErrBusy) || time.Since(began) != filesWait {
			t.Errorf("a request that waited %v: %v, want ErrBusy after %v", time.Since(began), err, filesWait)
		}
		gone, cancel := context.WithCancel(t.Context())
		cancel()
		if err := n.MakeDir(gone, s, filePath(t, "e")); !errors.Is(err, context.Canceled) {
			t.Errorf("a request nobody waits for: %v, want context.Canceled", err)
		}
		third := make(chan error, 1)
		go func() { third <- n.MakeDir(t.Context(), s, filePath(t, "f")) }()
		synctest.Wait()
		release()
		for _, c := range []chan error{first, other, third} {
			if err := <-c; err != nil {
				t.Errorf("a request in turn: %v", err)
			}
		}
		if err := <-second; !errors.Is(err, nodeapi.ErrBusy) {
			t.Errorf("the second waited as long as the one after it: %v, want ErrBusy", err)
		}
	})
}

func TestShutdownEndsFileRequests(t *testing.T) {
	n, r, _ := newTestNode(t)
	r.holdWorlds()
	done := inBackground(t, r, func() error { return n.MakeDir(context.Background(), testServer(1), filePath(t, "x")) })

	if err := n.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("the request: %v, want context.Canceled", err)
	}
	if _, err := n.ListFiles(t.Context(), testServer(1), nodeapi.FilePath{}); !errors.Is(err, ErrClosed) {
		t.Errorf("ListFiles after a shutdown: %v, want ErrClosed", err)
	}
}

// TestFilesNeedARunnerThatHasThem is a runner without worlds.
func TestFilesNeedARunnerThatHasThem(t *testing.T) {
	n, err := Open(t.Context(), startOnly{}, Options{Servers: t.TempDir(), Backups: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.MakeDir(t.Context(), testServer(1), filePath(t, "x")); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("MakeDir: %v, want ErrUnsupported", err)
	}
}
