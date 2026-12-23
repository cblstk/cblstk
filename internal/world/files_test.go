package world_test

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

func filePath(t *testing.T, s string) nodeapi.FilePath {
	t.Helper()
	p, err := nodeapi.ParseFilePath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// noSink is for requests that read nothing.
func noSink(int64) (io.Writer, error) { return nil, errors.New("nothing is read") }

// do sends req with content to the world in dir, and returns what it reads.
func do(t *testing.T, dir string, req world.Request, content string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	size := int64(-1)
	err := world.Do(openRoot(t, dir), req, strings.NewReader(content), func(n int64) (io.Writer, error) {
		size = n
		return &out, nil
	})
	if err == nil && size >= 0 && size != int64(out.Len()) {
		t.Errorf("the size given is %d, but %d bytes came", size, out.Len())
	}
	return out.String(), err
}

func list(t *testing.T, dir, folder string) (nodeapi.FileList, error) {
	t.Helper()
	out, err := do(t, dir, world.Request{Op: world.OpList, Path: filePath(t, folder)}, "")
	var l nodeapi.FileList
	if err == nil {
		if err := json.Unmarshal([]byte(out), &l); err != nil {
			t.Fatalf("list %q: %v", out, err)
		}
	}
	return l, err
}

func symlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

func fifo(t *testing.T, name string) {
	t.Helper()
	if err := syscall.Mkfifo(name, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestListAFolder(t *testing.T) {
	dir := t.TempDir()
	writeWorld(t, dir, map[string]file{
		"mods/b.jar":                {"bb", 0o644},
		"mods/A.jar":                {"a", 0o644},
		"mods/zz/x.txt":             {"", 0o644},
		"mods/c" + world.PartSuffix: {"half", 0o644},
		"mods/bad\nname":            {"", 0o644},
	})
	symlink(t, "b.jar", filepath.Join(dir, "mods", "link.jar"))
	fifo(t, filepath.Join(dir, "mods", "pipe"))

	l, err := list(t, dir, "mods")
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	type entry struct {
		name string
		kind nodeapi.FileKind
		size int64
	}
	var got []entry
	for _, e := range l.Entries {
		got = append(got, entry{e.Name, e.Kind, e.Size})
		if e.ModTime.IsZero() {
			t.Errorf("%s has no time", e.Name)
		}
	}
	want := []entry{
		{"zz", nodeapi.KindFolder, 0},
		{"A.jar", nodeapi.KindFile, 1},
		{"b.jar", nodeapi.KindFile, 2},
		{"bad\ufffdname", nodeapi.KindOther, 0},
		{"link.jar", nodeapi.KindOther, 0},
		{"pipe", nodeapi.KindOther, 0},
	}
	if len(got) != len(want) || l.More {
		t.Fatalf("list = %+v, more: %t; want %+v", got, l.More, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestListTheServersFolder(t *testing.T) {
	dir := t.TempDir()
	writeWorld(t, dir, map[string]file{
		"eula.txt": {"", 0o644}, world.TemplateMarker: {"", 0o644}, world.InstalledMarker: {"", 0o644},
	})

	l, err := list(t, dir, "")

	if err != nil || len(l.Entries) != 1 || l.Entries[0].Name != "eula.txt" {
		t.Errorf("list = %+v, %v; want eula.txt without cblstk's own files", l, err)
	}
}

func TestReadAFile(t *testing.T) {
	dir := t.TempDir()
	writeWorld(t, dir, map[string]file{"config/a.toml": {"x = 1\n", 0o644}, "empty": {"", 0o644}})

	for name, want := range map[string]string{"config/a.toml": "x = 1\n", "empty": ""} {
		got, err := do(t, dir, world.Request{Op: world.OpRead, Path: filePath(t, name)}, "")
		if err != nil || got != want {
			t.Errorf("read %s = %q, %v; want %q", name, got, err, want)
		}
	}
}

func TestReadStopsWhenItsSinkRefuses(t *testing.T) {
	dir := t.TempDir()
	writeWorld(t, dir, map[string]file{"big": {"12345", 0o644}})

	err := world.Do(openRoot(t, dir), world.Request{Op: world.OpRead, Path: filePath(t, "big")}, nil, func(size int64) (io.Writer, error) {
		if size != 5 {
			t.Errorf("size = %d, want 5", size)
		}
		return nil, nodeapi.ErrFileTooBig
	})

	if !errors.Is(err, nodeapi.ErrFileTooBig) {
		t.Errorf("read: %v, want the sink's error", err)
	}
}

func sum(content string) string {
	s := sha256.Sum256([]byte(content))
	return hex.EncodeToString(s[:])
}

func TestWriteAFile(t *testing.T) {
	tests := []struct {
		name string
		path string
		rule nodeapi.WriteRule
		want map[string]file
	}{
		{name: "a new one", path: "new.txt", want: map[string]file{"old.txt": {"old", 0o600}, "new.txt": {"new", 0o644}}},
		{name: "over another", path: "old.txt", rule: nodeapi.WriteRule{Replace: true}, want: map[string]file{"old.txt": {"new", 0o600}}},
		{name: "over the one that was read", path: "old.txt", rule: nodeapi.WriteRule{Sum: sum("old")}, want: map[string]file{"old.txt": {"new", 0o600}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeWorld(t, dir, map[string]file{"old.txt": {"old", 0o600}})

			if _, err := do(t, dir, world.Request{Op: world.OpWrite, Path: filePath(t, tt.path), Rule: tt.rule}, "new"); err != nil {
				t.Fatalf("write: %v", err)
			}

			wantWorld(t, dir, tt.want)
		})
	}
}

// TestAWriteCutShortLeavesNothing is an upload whose browser went away.
func TestAWriteCutShortLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	writeWorld(t, dir, map[string]file{"old.txt": {"old", 0o644}})
	gone := errors.New("the browser went away")

	req := world.Request{Op: world.OpWrite, Path: filePath(t, "old.txt"), Rule: nodeapi.WriteRule{Replace: true}}
	err := world.Do(openRoot(t, dir), req, io.MultiReader(strings.NewReader("half"), iotest.ErrReader(gone)), noSink)

	if !errors.Is(err, gone) {
		t.Errorf("write: %v, want the reader's error", err)
	}
	wantWorld(t, dir, map[string]file{"old.txt": {"old", 0o644}})
}

func TestMakeMoveAndRemove(t *testing.T) {
	dir := t.TempDir()
	writeWorld(t, dir, map[string]file{"mods/a.jar": {"a", 0o644}, "old/deep/x": {"", 0o644}})
	symlink(t, "mods", filepath.Join(dir, "link"))
	steps := []world.Request{
		{Op: world.OpMakeDir, Path: filePath(t, "plugins")},
		{Op: world.OpMove, Path: filePath(t, "mods/a.jar"), To: filePath(t, "plugins/b.jar")},
		{Op: world.OpRemove, Path: filePath(t, "old")},
		{Op: world.OpRemove, Path: filePath(t, "link")}, // the link, not what it leads to
	}
	for _, req := range steps {
		if _, err := do(t, dir, req, ""); err != nil {
			t.Fatalf("%s %s: %v", req.Op, req.Path, err)
		}
	}

	wantWorld(t, dir, map[string]file{
		"mods": {"<dir>", 0o755}, "plugins": {"<dir>", 0o755}, "plugins/b.jar": {"a", 0o644},
	})
}

func TestFileRequestsRefused(t *testing.T) {
	outside := t.TempDir()
	writeWorld(t, outside, map[string]file{"secret": {"secret", 0o644}})
	replace := nodeapi.WriteRule{Replace: true}
	tests := []struct {
		name string
		op   world.Op
		path string
		to   string
		rule nodeapi.WriteRule
		want error
	}{
		{name: "list a missing folder", op: world.OpList, path: "nope", want: nodeapi.ErrNoFile},
		{name: "list a file", op: world.OpList, path: "a.txt", want: nodeapi.ErrNotFolder},
		{name: "list through a link", op: world.OpList, path: "in", want: nodeapi.ErrNotFolder},
		{name: "list a link out", op: world.OpList, path: "out", want: nodeapi.ErrNotFolder},
		{name: "read a missing file", op: world.OpRead, path: "nope", want: nodeapi.ErrNoFile},
		{name: "read in a missing folder", op: world.OpRead, path: "nope/a", want: nodeapi.ErrNoFile},
		{name: "read a folder", op: world.OpRead, path: "dir", want: nodeapi.ErrNotFile},
		{name: "read a link", op: world.OpRead, path: "link", want: nodeapi.ErrNotFile},
		{name: "read a pipe", op: world.OpRead, path: "pipe", want: nodeapi.ErrNotFile},
		{name: "read through a link", op: world.OpRead, path: "in/b.txt", want: nodeapi.ErrNotFolder},
		{name: "read through a link out", op: world.OpRead, path: "out/secret", want: nodeapi.ErrNotFolder},
		{name: "read cblstk's own", op: world.OpRead, path: world.TemplateMarker, want: nodeapi.ErrInvalidFilePath},
		{name: "read in a reserved folder", op: world.OpRead, path: "x" + world.PartSuffix + "/f", want: nodeapi.ErrInvalidFilePath},
		{name: "read the server's folder", op: world.OpRead, path: "", want: nodeapi.ErrNotFile},
		{name: "write over a file unasked", op: world.OpWrite, path: "a.txt", want: nodeapi.ErrFileExists},
		{name: "write over a changed file", op: world.OpWrite, path: "a.txt", rule: nodeapi.WriteRule{Sum: sum("before")}, want: nodeapi.ErrFileChanged},
		{name: "write over a file that is gone", op: world.OpWrite, path: "nope", rule: nodeapi.WriteRule{Sum: sum("a")}, want: nodeapi.ErrFileChanged},
		{name: "write over a folder", op: world.OpWrite, path: "dir", rule: replace, want: nodeapi.ErrNotFile},
		{name: "write over a link", op: world.OpWrite, path: "link", rule: replace, want: nodeapi.ErrNotFile},
		{name: "write in a missing folder", op: world.OpWrite, path: "nope/a", want: nodeapi.ErrNoFile},
		{name: "write in a file", op: world.OpWrite, path: "a.txt/b", want: nodeapi.ErrNotFolder},
		{name: "write through a link out", op: world.OpWrite, path: "out/new", want: nodeapi.ErrNotFolder},
		{name: "write the marker", op: world.OpWrite, path: world.TemplateMarker, want: nodeapi.ErrInvalidFilePath},
		{name: "write the server's folder", op: world.OpWrite, path: "", rule: replace, want: nodeapi.ErrNotFile},
		{name: "make a folder that is there", op: world.OpMakeDir, path: "dir", want: nodeapi.ErrFileExists},
		{name: "make a folder in none", op: world.OpMakeDir, path: "nope/x", want: nodeapi.ErrNoFile},
		{name: "move a missing file", op: world.OpMove, path: "nope", to: "x", want: nodeapi.ErrNoFile},
		{name: "move over a file", op: world.OpMove, path: "dir/b.txt", to: "a.txt", want: nodeapi.ErrFileExists},
		{name: "move over itself", op: world.OpMove, path: "a.txt", to: "a.txt", want: nodeapi.ErrFileExists},
		{name: "move into a missing folder", op: world.OpMove, path: "a.txt", to: "nope/a.txt", want: nodeapi.ErrNoFile},
		{name: "move out through a link", op: world.OpMove, path: "a.txt", to: "out/a.txt", want: nodeapi.ErrNotFolder},
		{name: "move a folder into itself", op: world.OpMove, path: "dir", to: "dir/sub", want: nodeapi.ErrInvalidFilePath},
		{name: "move to a reserved name", op: world.OpMove, path: "a.txt", to: world.InstalledMarker, want: nodeapi.ErrInvalidFilePath},
		{name: "move nowhere", op: world.OpMove, path: "a.txt", to: "", want: nodeapi.ErrFileExists},
		{name: "move the server's folder", op: world.OpMove, path: "", to: "x", want: nodeapi.ErrInvalidFilePath},
		{name: "remove a missing file", op: world.OpRemove, path: "nope", want: nodeapi.ErrNoFile},
		{name: "remove through a link out", op: world.OpRemove, path: "out/secret", want: nodeapi.ErrNotFolder},
		{name: "remove the marker", op: world.OpRemove, path: world.TemplateMarker, want: nodeapi.ErrInvalidFilePath},
		{name: "remove the server's folder", op: world.OpRemove, path: "", want: nodeapi.ErrInvalidFilePath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeWorld(t, dir, map[string]file{
				"a.txt": {"a", 0o644}, "dir/b.txt": {"b", 0o644}, world.TemplateMarker: {"", 0o644},
			})
			symlink(t, "a.txt", filepath.Join(dir, "link"))
			symlink(t, "dir", filepath.Join(dir, "in"))
			symlink(t, outside, filepath.Join(dir, "out"))
			fifo(t, filepath.Join(dir, "pipe"))
			before := readWorld(t, dir)

			out, err := do(t, dir, world.Request{Op: tt.op, Path: filePath(t, tt.path), To: filePath(t, tt.to), Rule: tt.rule}, "new")

			if !errors.Is(err, tt.want) || out != "" {
				t.Errorf("%s = %q, %v; want %v", tt.op, out, err, tt.want)
			}
			wantWorld(t, dir, before)
			wantWorld(t, outside, map[string]file{"secret": {"secret", 0o644}})
		})
	}
}

func TestAnUnknownRequestIsRefused(t *testing.T) {
	if _, err := do(t, t.TempDir(), world.Request{Op: "chmod"}, ""); err == nil {
		t.Error("no error for an unknown request")
	}
}

// TestWhileTheServerRuns is what may change under a running server.
func TestWhileTheServerRuns(t *testing.T) {
	tests := []struct {
		name string
		op   world.Op
		path string
		want error
	}{
		{name: "read world data", op: world.OpRead, path: "world/level.dat"},
		{name: "a config", op: world.OpWrite, path: "config/a.toml"},
		{name: "the properties", op: world.OpWrite, path: "server.properties"},
		{name: "a new mod", op: world.OpWrite, path: "mods/new.jar"},
		{name: "a new folder", op: world.OpMakeDir, path: "plugins"},
		{name: "a data pack", op: world.OpWrite, path: "world/datapacks/p.zip"},
		{name: "in a data pack", op: world.OpMakeDir, path: "world/datapacks/pack/data"},
		{name: "a list like the server's, elsewhere", op: world.OpWrite, path: "config/ops.json"},
		{name: "a folder with a name like it", op: world.OpWrite, path: "config/datapacks.txt"},
		{name: "level.dat", op: world.OpWrite, path: "world/level.dat", want: nodeapi.ErrRunning},
		{name: "a region", op: world.OpWrite, path: "world/region/r.0.0.mca", want: nodeapi.ErrRunning},
		{name: "a folder in a world", op: world.OpMakeDir, path: "world/new", want: nodeapi.ErrRunning},
		{name: "a nested world", op: world.OpWrite, path: "worlds/two/data/x.dat", want: nodeapi.ErrRunning},
		{name: "ops", op: world.OpWrite, path: "ops.json", want: nodeapi.ErrRunning},
		{name: "the whitelist", op: world.OpWrite, path: "whitelist.json", want: nodeapi.ErrRunning},
		{name: "banned players", op: world.OpWrite, path: "banned-players.json", want: nodeapi.ErrRunning},
		{name: "banned addresses", op: world.OpWrite, path: "banned-ips.json", want: nodeapi.ErrRunning},
		{name: "the user cache", op: world.OpWrite, path: "usercache.json", want: nodeapi.ErrRunning},
		{name: "a removal", op: world.OpRemove, path: "config/a.toml", want: nodeapi.ErrRunning},
		{name: "a move", op: world.OpMove, path: "config/a.toml", want: nodeapi.ErrRunning},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeWorld(t, dir, map[string]file{
				"config/a.toml": {"a", 0o644}, "mods/old.jar": {"", 0o644}, "world/level.dat": {"level", 0o644},
				"world/region/r.0.0.mca": {"", 0o644}, "world/datapacks/pack/pack.mcmeta": {"", 0o644},
				"worlds/two/level.dat": {"", 0o644}, "worlds/two/data/y": {"", 0o644},
			})
			req := world.Request{
				Op: tt.op, Path: filePath(t, tt.path), To: filePath(t, "config/moved"),
				Rule: nodeapi.WriteRule{Replace: true}, Running: true,
			}

			if _, err := do(t, dir, req, "new"); !errors.Is(err, tt.want) {
				t.Errorf("while it runs: %v, want %v", err, tt.want)
			}
			if tt.want == nil {
				return
			}
			req.Running = false
			if _, err := do(t, dir, req, "new"); err != nil {
				t.Errorf("once it is stopped: %v", err)
			}
		})
	}
}

func sums(t *testing.T, dir, folder string) ([]nodeapi.FileSum, error) {
	t.Helper()
	out, err := do(t, dir, world.Request{Op: world.OpSums, Path: filePath(t, folder)}, "")
	var l []nodeapi.FileSum
	if err == nil {
		if err := json.Unmarshal([]byte(out), &l); err != nil {
			t.Fatalf("sums %q: %v", out, err)
		}
	}
	return l, err
}

func TestSumsOfAFolder(t *testing.T) {
	dir := t.TempDir()
	writeWorld(t, dir, map[string]file{
		"mods/b.jar":                {"bb", 0o644},
		"mods/A.jar":                {"a", 0o644},
		"mods/zz/x.jar":             {"x", 0o644},
		"mods/c" + world.PartSuffix: {"half", 0o644},
		"empty.txt":                 {"", 0o644},
	})
	symlink(t, "b.jar", filepath.Join(dir, "mods", "link.jar"))
	fifo(t, filepath.Join(dir, "mods", "pipe"))

	got, err := sums(t, dir, "mods")
	sum := func(s string) string { return fmt.Sprintf("%x", sha512.Sum512([]byte(s))) }
	want := []nodeapi.FileSum{{Name: "A.jar", Size: 1, SHA512: sum("a")}, {Name: "b.jar", Size: 2, SHA512: sum("bb")}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("sums = %+v, %v; want only the two files, %+v", got, err, want)
	}

	for path, wantErr := range map[string]error{"none": nodeapi.ErrNoFile, "empty.txt": nodeapi.ErrNotFolder} {
		if _, err := sums(t, dir, path); !errors.Is(err, wantErr) {
			t.Errorf("sums of %s: %v, want %v", path, err, wantErr)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "bare"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := sums(t, dir, "bare"); err != nil || len(got) != 0 {
		t.Errorf("sums of an empty folder = %v, %v", got, err)
	}
	if os.Geteuid() != 0 { // root reads everything
		writeWorld(t, dir, map[string]file{"locked/a.jar": {"a", 0o000}})
		if got, err := sums(t, dir, "locked"); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("sums with a file nobody can read = %v, %v; want ErrPermission", got, err)
		}
	}
	if req := (world.Request{Op: world.OpSums}); !req.Reads() {
		t.Error("a request for sums does not count as reading")
	}
}
