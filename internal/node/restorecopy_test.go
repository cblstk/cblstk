package node

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// copyOf returns a backup of a world with one file that has content.
func copyOf(t *testing.T, name, content string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// readerFunc is a reader that a test makes up.
type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func (r *fakeRunner) restoreCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.restores)
}

func (r *fakeRunner) restoring() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.begun > 0
}

// wantUntouched checks that a restore of server id failed before its world was
// touched, and left nothing.
func wantUntouched(t *testing.T, n *Local, r *fakeRunner, id int64) {
	t.Helper()
	if got := r.restoreCount(); got != 0 {
		t.Errorf("the world was replaced %d times", got)
	}
	b := backups(t, n, id)
	if b.Task != nodeapi.TaskNone || b.Last.Task != nodeapi.TaskRestore || !b.Last.Failed {
		t.Errorf("its task is %q and the last one %+v, want a failed restore", b.Task, b.Last)
	}
	if got := files(t, n.backupDir(id)); len(got) != 0 {
		t.Errorf("files are left: %q", got)
	}
}

func TestRestoreCopy(t *testing.T) {
	n, r, events := newTestNode(t)
	give := copyOf(t, "level.dat", "from far away")
	content := bytes.NewReader(give)
	before := time.Now()

	err := n.RestoreCopy(t.Context(), testServer(40), readerFunc(func(p []byte) (int, error) {
		// From its first byte on, the server is busy, and its world as it was.
		if b := backups(t, n, 40); b.Task != nodeapi.TaskRestore || r.restoreCount() != 0 {
			t.Errorf("meanwhile the task is %q, and %d worlds were replaced", b.Task, r.restoreCount())
		}
		if err := n.StartServer(t.Context(), testServer(40)); !errors.Is(err, nodeapi.ErrBusy) {
			t.Errorf("StartServer meanwhile = %v, want ErrBusy", err)
		}
		return content.Read(p[:min(len(p), 50)])
	}))

	if err != nil {
		t.Fatalf("RestoreCopy: %v", err)
	}
	if r.restored != string(give) || len(r.restores) != 1 || r.restores[0].ID != 40 || r.restores[0].Dir != "/srv/mc" {
		t.Errorf("restored %d bytes with %+v, want the copy with the server's spec", len(r.restored), r.restores)
	}
	b := backups(t, n, 40)
	if b.Task != nodeapi.TaskNone || b.Last.Task != nodeapi.TaskRestore || b.Last.Failed || b.Last.At.Before(before) || b.Last.Backup != (nodeapi.BackupName{}) {
		t.Errorf("its task is %q and the last one %+v, want a restore from no backup, done just now", b.Task, b.Last)
	}
	if got := files(t, n.backupDir(40)); len(got) != 0 {
		t.Errorf("files are left: %q", got)
	}
	startRunning(t, n, r, events, 40)
}

func TestRestoreCopyKeepsTheWorldFromABadCopy(t *testing.T) {
	good := copyOf(t, "level.dat", "from far away")
	broken := errors.New("the connection broke")
	for name, tt := range map[string]struct {
		give io.Reader
		want error // nil for any
	}{
		"empty":             {give: bytes.NewReader(nil)},
		"no archive":        {give: bytes.NewReader([]byte("hello"))},
		"cut short":         {give: bytes.NewReader(good[:len(good)-1])},
		"damaged":           {give: bytes.NewReader(append(bytes.Clone(good[:len(good)-8]), make([]byte, 8)...))},
		"more after it":     {give: bytes.NewReader(append(bytes.Clone(good), 1))},
		"a way out":         {give: bytes.NewReader(copyOf(t, "../escape", "x"))},
		"it breaks":         {give: io.MultiReader(bytes.NewReader(good[:50]), readerFunc(func([]byte) (int, error) { return 0, broken })), want: broken},
		"it breaks at last": {give: io.MultiReader(bytes.NewReader(good), readerFunc(func([]byte) (int, error) { return 0, broken })), want: broken},
	} {
		t.Run(name, func(t *testing.T) {
			n, r, _ := newTestNode(t)
			if err := n.RestoreCopy(t.Context(), testServer(41), tt.give); err == nil || !errors.Is(err, tt.want) && tt.want != nil {
				t.Errorf("RestoreCopy = %v, want %v", err, tt.want)
			}
			wantUntouched(t, n, r, 41)
		})
	}
}

func TestRestoreCopyHasABackupsLimits(t *testing.T) {
	give := copyOf(t, "level.dat", "from far away")
	for name, tt := range map[string]struct {
		change  func(*config)
		wantErr bool
	}{
		"as much as it may":  {change: func(c *config) { c.backupMax = int64(len(give)) }},
		"one byte more":      {change: func(c *config) { c.backupMax = int64(len(give)) - 1 }, wantErr: true},
		"no space left":      {change: func(c *config) { c.free = func(string) (uint64, error) { return c.minFree - 1, nil } }, wantErr: true},
		"just enough of it":  {change: func(c *config) { c.free = func(string) (uint64, error) { return c.minFree, nil } }},
		"space can't be had": {change: func(c *config) { c.free = func(string) (uint64, error) { return 0, errors.New("no") } }, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			n, r, _ := newTestNode(t)
			n.cfg.minFree = 1 << 20
			tt.change(&n.cfg)
			err := n.RestoreCopy(t.Context(), testServer(42), bytes.NewReader(give))
			if (err != nil) != tt.wantErr {
				t.Fatalf("RestoreCopy = %v, want an error: %t", err, tt.wantErr)
			}
			if tt.wantErr {
				wantUntouched(t, n, r, 42)
			}
		})
	}
}

func TestRestoreCopyRefuses(t *testing.T) {
	n, r, events := newTestNode(t)
	untouched := readerFunc(func([]byte) (int, error) {
		t.Error("the copy was read")
		return 0, io.EOF
	})
	if err := n.StartServer(t.Context(), testServer(43)); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 43, nodeapi.StateStopped, nodeapi.StateStarting)
	if err := n.RestoreCopy(t.Context(), testServer(43), untouched); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("RestoreCopy while starting = %v, want ErrBusy", err)
	}
	r.last().emit(doneLine)
	wantEvent(t, events, 43, nodeapi.StateStarting, nodeapi.StateRunning)
	if err := n.RestoreCopy(t.Context(), testServer(43), untouched); !errors.Is(err, nodeapi.ErrRunning) {
		t.Errorf("RestoreCopy while running = %v, want ErrRunning", err)
	}
	r.last().exit(0, nil)
	if err := n.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := n.RestoreCopy(t.Context(), testServer(44), untouched); !errors.Is(err, ErrClosed) {
		t.Errorf("RestoreCopy of a closed node = %v, want ErrClosed", err)
	}
}

// Whoever asked can give up as long as the world is as it was, and so can the
// node.
func TestRestoreCopyCutShort(t *testing.T) {
	for _, name := range []string{"by who asked", "by a shutdown"} {
		t.Run(name, func(t *testing.T) {
			n, r, _ := newTestNode(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			down := make(chan error, 1)
			content, reads := bytes.NewReader(copyOf(t, "level.dat", "x")), 0
			err := n.RestoreCopy(ctx, testServer(45), readerFunc(func(p []byte) (int, error) {
				if reads++; reads == 2 {
					if name == "by who asked" {
						cancel()
					} else {
						go func() { down <- n.Shutdown(t.Context()) }()
					}
				}
				if reads > 2 {
					time.Sleep(10 * time.Millisecond) // it takes a moment to be noticed
				}
				return content.Read(p[:1])
			}))
			if !errors.Is(err, context.Canceled) || content.Len() == 0 {
				t.Errorf("RestoreCopy = %v with %d bytes left, want it cut before the end", err, content.Len())
			}
			wantUntouched(t, n, r, 45)
			if name == "by a shutdown" {
				if err := <-down; err != nil {
					t.Errorf("Shutdown = %v", err)
				}
			}
		})
	}
}

// Half a world is no use to anyone, so what has begun is brought to its end.
func TestRestoreCopyFinishesAWorldItHasBegun(t *testing.T) {
	n, r, _ := newTestNode(t)
	release := r.holdWorlds()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	content := bytes.NewReader(copyOf(t, "level.dat", "x"))
	go func() { done <- n.RestoreCopy(ctx, testServer(46), content) }()
	for deadline := time.Now().Add(5 * time.Second); !r.restoring(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the restore doesn't begin")
		}
	}
	// A start of cblstk removes a file of that name.
	if got := files(t, n.backupDir(46)); !slices.Equal(got, []string{"copy.tar.gz.part"}) {
		t.Errorf("meanwhile there are the files %q", got)
	}
	cancel()
	release()
	if err := <-done; err != nil || r.restoreCount() != 1 {
		t.Errorf("RestoreCopy = %v, and %d worlds were replaced", err, r.restoreCount())
	}
}

func TestRestoreCopyNeedsARunnerWithWorlds(t *testing.T) {
	n, err := open(t.Context(), startOnly{&fakeRunner{}}, config{numCPU: 1, ping: noPing, backups: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.RestoreCopy(t.Context(), testServer(47), nil); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("RestoreCopy = %v, want ErrUnsupported", err)
	}
}
