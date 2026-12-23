package node

import (
	"crypto/sha512"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

const contentURL = "https://cdn.modrinth.com/data/x/versions/y/"

// newContentFixture is an install fixture whose runner does file requests
// for real, on a server that has files. Modrinth serves each of source by
// its name.
func newContentFixture(t *testing.T, cfg config, source, files map[string]string) *installFixture {
	t.Helper()
	f := newInstallFixture(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		body, ok := source[strings.TrimPrefix(r.URL.Path, "/data/x/versions/y/")]
		if !ok || r.Host != "cdn.modrinth.com" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	})
	f.r.real = &runner.Process{Root: filepath.Dir(f.srv.Dir)}
	if err := os.MkdirAll(f.srv.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(f.srv.Dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// add installs the file name, which hashes to what content does, in dir.
func add(t *testing.T, dir, name, content, replaces string) nodeapi.FileInstall {
	t.Helper()
	c, err := nodeapi.ParseContent(contentURL+name, name, fmt.Sprintf("%x", sha512.Sum512([]byte(content))))
	if err != nil {
		t.Fatal(err)
	}
	return nodeapi.FileInstall{Content: c, Dir: filePath(t, dir), Replaces: filePath(t, replaces)}
}

// installFiles runs an InstallFiles to its end and returns whether it worked.
func (f *installFixture) installFiles(t *testing.T, list ...nodeapi.FileInstall) bool {
	t.Helper()
	if err := f.InstallFiles(t.Context(), f.srv, list); err != nil {
		t.Fatalf("InstallFiles: %v", err)
	}
	last := waitTask(t, f.Local, f.srv.ID).Last
	if last.Task != nodeapi.TaskContent || last.At.IsZero() {
		t.Errorf("last task = %+v, want the content", last)
	}
	return !last.Failed
}

// tree is every file of the server, by its path.
func (f *installFixture) tree(t *testing.T) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(f.srv.Dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		name, relErr := filepath.Rel(f.srv.Dir, path)
		got[name] = string(data)
		return errors.Join(err, relErr)
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (f *installFixture) wantTree(t *testing.T, want map[string]string) {
	t.Helper()
	got := f.tree(t)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the server's files = %q, want %q", got, want)
	}
	if left, err := os.ReadDir(f.cfg.backups); err != nil || len(left) != 0 {
		t.Errorf("left beside the backups: %v, %v", left, err)
	}
}

func TestInstallFiles(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		give  func(t *testing.T) []nodeapi.FileInstall
		want  map[string]string
	}{
		{
			name:  "new files, in folders that are not there",
			files: map[string]string{"world/level.dat": ""},
			give: func(t *testing.T) []nodeapi.FileInstall {
				return []nodeapi.FileInstall{add(t, "mods", "a.jar", "a's", ""), add(t, "world/datapacks", "p.zip", "p's", "")}
			},
			want: map[string]string{"mods/a.jar": "a's", "world/datapacks/p.zip": "p's", "world/level.dat": ""},
		},
		{
			name:  "over an older file",
			files: map[string]string{"mods/a-1.jar": "old", "mods/b.jar": "b's"},
			give: func(t *testing.T) []nodeapi.FileInstall {
				return []nodeapi.FileInstall{add(t, "mods", "a.jar", "a's", "mods/a-1.jar")}
			},
			want: map[string]string{"mods/a.jar": "a's", "mods/b.jar": "b's"},
		},
		{
			name:  "over one of the same name",
			files: map[string]string{"mods/a.jar": "old"},
			give: func(t *testing.T) []nodeapi.FileInstall {
				return []nodeapi.FileInstall{add(t, "mods", "a.jar", "a's", "mods/a.jar")}
			},
			want: map[string]string{"mods/a.jar": "a's"},
		},
		{
			name:  "again, after a crash before the old file went",
			files: map[string]string{"mods/a.jar": "a's", "mods/a-1.jar": "old"},
			give: func(t *testing.T) []nodeapi.FileInstall {
				return []nodeapi.FileInstall{add(t, "mods", "a.jar", "a's", "mods/a-1.jar")}
			},
			want: map[string]string{"mods/a.jar": "a's"},
		},
		{
			name: "over a file that is gone",
			give: func(t *testing.T) []nodeapi.FileInstall {
				return []nodeapi.FileInstall{add(t, "mods", "a.jar", "a's", "mods/a-1.jar")}
			},
			want: map[string]string{"mods/a.jar": "a's"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newContentFixture(t, config{}, map[string]string{"a.jar": "a's", "p.zip": "p's"}, tt.files)
			if !f.installFiles(t, tt.give(t)...) {
				t.Fatalf("it failed: %s", f.logged)
			}
			f.wantTree(t, tt.want)
		})
	}
}

// TestInstallFilesFailures: whatever goes wrong with one download, nothing
// in the server changes.
func TestInstallFilesFailures(t *testing.T) {
	before := map[string]string{"mods/a-1.jar": "old", "mods/taken.jar": "the owner's"}
	tests := []struct {
		name string
		cfg  config
		bad  func(t *testing.T) nodeapi.FileInstall
	}{
		{name: "another hash", bad: func(t *testing.T) nodeapi.FileInstall { return add(t, "mods", "b.jar", "tampered", "") }},
		{name: "not there", bad: func(t *testing.T) nodeapi.FileInstall { return add(t, "mods", "none.jar", "", "") }},
		{name: "too big", cfg: config{installMax: 3}, bad: func(t *testing.T) nodeapi.FileInstall { return add(t, "mods", "b.jar", "b's own", "") }},
		{name: "a full disk", cfg: config{minFree: 10, free: func(string) (uint64, error) { return 9, nil }},
			bad: func(t *testing.T) nodeapi.FileInstall { return add(t, "mods", "b.jar", "b's own", "") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newContentFixture(t, tt.cfg, map[string]string{"a.jar": "a's", "b.jar": "b's own"}, before)
			if f.installFiles(t, add(t, "mods", "a.jar", "a's", "mods/a-1.jar"), tt.bad(t)) {
				t.Error("it did not fail")
			}
			f.wantTree(t, before)
		})
	}
}

// TestInstallFilesKeepsTheOwnersFile: a name that is taken by something else
// is never written over.
func TestInstallFilesKeepsTheOwnersFile(t *testing.T) {
	before := map[string]string{"mods/a.jar": "the owner's"}
	f := newContentFixture(t, config{}, map[string]string{"a.jar": "a's"}, before)
	if f.installFiles(t, add(t, "mods", "a.jar", "a's", "")) {
		t.Error("it did not fail")
	}
	f.wantTree(t, before)
	if !strings.Contains(f.logged.String(), nodeapi.ErrFileExists.Error()) {
		t.Errorf("the log does not say why: %s", f.logged)
	}
}

// TestInstallFilesStaysOnModrinth: a loader's host is none of content's.
func TestInstallFilesStaysOnModrinth(t *testing.T) {
	for to, want := range map[string]bool{
		contentURL + "moved.jar":                          true,
		"https://piston-data.mojang.com/moved.jar":        false,
		"http://cdn.modrinth.com/data/x/versions/y/m.jar": false,
	} {
		f := newContentFixture(t, config{}, nil, nil)
		var asked []string
		g := newInstallFixture(t, config{}, func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.Host)
			if strings.HasSuffix(r.URL.Path, "/a.jar") {
				http.Redirect(w, r, to, http.StatusFound)
				return
			}
			_, _ = w.Write([]byte("a's"))
		})
		f.cfg.transport = g.cfg.transport
		if got := f.installFiles(t, add(t, "mods", "a.jar", "a's", "")); got != want {
			t.Errorf("a redirect to %s: worked = %t, want %t: %s", to, got, want, f.logged)
		}
		if !want && len(asked) != 1 {
			t.Errorf("the node asked %q, want nothing after the redirect", asked)
		}
	}
}

func TestInstallFilesByState(t *testing.T) {
	f := newContentFixture(t, config{}, map[string]string{"a.jar": "a's", "b.jar": "b's"}, map[string]string{"mods/b-1.jar": "old"})
	ctx := t.Context()
	fresh, over := add(t, "mods", "a.jar", "a's", ""), add(t, "mods", "b.jar", "b's", "mods/b-1.jar")
	if err := f.StartServer(ctx, f.srv); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, f.events, 1, nodeapi.StateStopped, nodeapi.StateStarting)
	if err := f.InstallFiles(ctx, f.srv, []nodeapi.FileInstall{fresh}); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("while it starts: %v, want ErrBusy", err)
	}
	f.r.last().emit(doneLine)
	wantEvent(t, f.events, 1, nodeapi.StateStarting, nodeapi.StateRunning)
	if err := f.InstallFiles(ctx, f.srv, []nodeapi.FileInstall{fresh, over}); !errors.Is(err, nodeapi.ErrRunning) {
		t.Errorf("a replacement while it runs: %v, want ErrRunning", err)
	}
	if !f.installFiles(t, fresh) {
		t.Errorf("a new file while it runs failed: %s", f.logged)
	}
	f.wantTree(t, map[string]string{"mods/a.jar": "a's", "mods/b-1.jar": "old"})
	if !slices.ContainsFunc(f.r.requests, func(r worldRequest) bool { return r.Running }) {
		t.Error("the runner was not told that the server runs")
	}
}

func TestInstallFilesHoldsTheServer(t *testing.T) {
	f := newContentFixture(t, config{}, map[string]string{"a.jar": "a's"}, nil)
	ctx := t.Context()
	release := f.r.holdWorlds()
	if err := f.InstallFiles(ctx, f.srv, []nodeapi.FileInstall{add(t, "mods", "a.jar", "a's", "")}); err != nil {
		t.Fatal(err)
	}
	if err := f.StartServer(ctx, f.srv); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("a start meanwhile: %v, want ErrBusy", err)
	}
	if err := f.InstallFiles(ctx, f.srv, nil); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("another meanwhile: %v, want ErrBusy", err)
	}
	if b := backups(t, f.Local, 1); b.Task != nodeapi.TaskContent {
		t.Errorf("task = %q, want content", b.Task)
	}
	release()
	waitTask(t, f.Local, 1)
}

func TestInstallFilesRefusesALongPath(t *testing.T) {
	f := newContentFixture(t, config{}, nil, nil)
	long := strings.Repeat(strings.Repeat("d", 200)+"/", 5) + "d"
	if err := f.InstallFiles(t.Context(), f.srv, []nodeapi.FileInstall{add(t, long, "a-long-name-of-a-mod.jar", "", "")}); !errors.Is(err, nodeapi.ErrInvalidFilePath) {
		t.Errorf("InstallFiles: %v, want ErrInvalidFilePath", err)
	}
}

func TestInstallFilesNeedsARunnerThatHasThem(t *testing.T) {
	n, err := Open(t.Context(), startOnly{}, Options{Servers: t.TempDir(), Backups: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.InstallFiles(t.Context(), testServer(1), nil); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("InstallFiles: %v, want ErrUnsupported", err)
	}
}
