package world_test

import (
	"crypto/sha512"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

func sum512(s string) string { return fmt.Sprintf("%x", sha512.Sum512([]byte(s))) }

// put is a change that puts content at path, where the pack had old, "" for
// nothing.
func put(t *testing.T, path, content, old string) world.Change {
	t.Helper()
	c := world.Change{Path: filePath(t, path), Sum: sum512(content), Size: int64(len(content))}
	if old != "" {
		c.Known, c.Only = []string{sum512(old)}, true
	}
	return c
}

// drop is a change that removes path, where the pack had old.
func drop(t *testing.T, path, old string) world.Change {
	t.Helper()
	return world.Change{Path: filePath(t, path), Known: []string{sum512(old)}}
}

// apply has the world in dir do changes, whose files have contents in order.
func apply(t *testing.T, dir string, changes []world.Change, contents ...string) error {
	t.Helper()
	content, err := world.Update{Version: "newversi", Changes: changes}.Content(strings.NewReader(strings.Join(contents, "")))
	if err != nil {
		t.Fatal(err)
	}
	return world.Do(openRoot(t, dir), world.Request{Op: world.OpApply}, content, noSink)
}

// filesIn is every regular file below dir and its content, but the marker,
// and every folder that is empty.
func filesIn(t *testing.T, dir string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(dir, func(name string, d os.DirEntry, err error) error {
		if err != nil || d.Name() == world.ModpackMarker {
			return err
		}
		rel, _ := filepath.Rel(dir, name)
		if d.IsDir() {
			if entries, _ := os.ReadDir(name); len(entries) == 0 && rel != "." {
				found[rel+"/"] = ""
			}
			return nil
		}
		data, err := os.ReadFile(name)
		found[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func packVersion(dir string) string {
	data, _ := os.ReadFile(filepath.Join(dir, world.ModpackMarker))
	return string(data)
}

func inWorld(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	tree := map[string]file{}
	for name, content := range files {
		tree[name] = file{content, 0o640}
	}
	writeWorld(t, dir, tree)
	return dir
}

func TestApply(t *testing.T) {
	off := func(c world.Change) world.Change { c.Switched = true; return c }
	tests := []struct {
		name     string
		have     map[string]string
		changes  []world.Change
		contents []string
		want     map[string]string
	}{
		{name: "a new file, in a new folder", changes: []world.Change{put(t, "config/a/b.toml", "new", "")}, contents: []string{"new"},
			want: map[string]string{"config/a/b.toml": "new"}},
		{name: "as in the old version", have: map[string]string{"a.toml": "old"}, changes: []world.Change{put(t, "a.toml", "new", "old")}, contents: []string{"new"},
			want: map[string]string{"a.toml": "new"}},
		{name: "changed since", have: map[string]string{"a.toml": "mine"}, changes: []world.Change{put(t, "a.toml", "new", "old")}, contents: []string{"new"},
			want: map[string]string{"a.toml": "new", "a.toml.old": "mine"}},
		{name: "changed since, for the second time", have: map[string]string{"a.toml": "mine", "a.toml.old": "mine once"}, changes: []world.Change{put(t, "a.toml", "new", "old")},
			contents: []string{"new"}, want: map[string]string{"a.toml": "new", "a.toml.old": "mine once", "a.toml.old2": "mine"}},
		{name: "somebody's own where the pack has a new file", have: map[string]string{"a.toml": "mine"}, changes: []world.Change{put(t, "a.toml", "new", "")},
			contents: []string{"new"}, want: map[string]string{"a.toml": "new", "a.toml.old": "mine"}},
		{name: "removed by the owner", changes: []world.Change{put(t, "a.toml", "new", "old")}, contents: []string{"new"}, want: map[string]string{}},
		{name: "new already", have: map[string]string{"a.toml": "new"}, changes: []world.Change{put(t, "a.toml", "new", "old")}, contents: []string{"new"},
			want: map[string]string{"a.toml": "new"}},
		{name: "gone from the pack", have: map[string]string{"a.toml": "old", "own": "x"}, changes: []world.Change{drop(t, "a.toml", "old")}, want: map[string]string{"own": "x"}},
		{name: "changed since, and gone from the pack", have: map[string]string{"a.toml": "mine"}, changes: []world.Change{drop(t, "a.toml", "old")},
			want: map[string]string{"a.toml": "mine"}},
		{name: "changed since, and set aside", have: map[string]string{"mods/a-1.jar": "mine", "mods/a-1.jar.old": "x"},
			changes: []world.Change{{Path: filePath(t, "mods/a-1.jar"), Known: []string{sum512("mine")}, Aside: true}}, want: map[string]string{"mods/a-1.jar.old": "x", "mods/a-1.jar.old2": "mine"}},
		{name: "gone from both", changes: []world.Change{drop(t, "none/a.toml", "old")}, want: map[string]string{}},
		{name: "one mod for another", have: map[string]string{"mods/a-1.jar": "1"}, changes: []world.Change{put(t, "mods/a-2.jar", "2", ""), drop(t, "mods/a-1.jar", "1")},
			contents: []string{"2"}, want: map[string]string{"mods/a-2.jar": "2"}},
		{name: "one that is off", have: map[string]string{"mods/a.jar.disabled": "1", "mods/b.jar.disabled": "1"},
			changes: []world.Change{off(put(t, "mods/a.jar", "2", "1")), off(drop(t, "mods/b.jar", "1"))}, contents: []string{"2"}, want: map[string]string{"mods/a.jar.disabled": "2"}},
		{name: "one that is on, and a copy that is off", have: map[string]string{"mods/a.jar": "1", "mods/a.jar.disabled": "own"},
			changes: []world.Change{off(put(t, "mods/a.jar", "2", "1"))}, contents: []string{"2"}, want: map[string]string{"mods/a.jar": "2", "mods/a.jar.disabled": "own"}},
		{name: "put and dropped: put wins", have: map[string]string{"mods/a.jar": "1"}, changes: []world.Change{put(t, "mods/a.jar", "2", "1"), drop(t, "mods/a.jar", "2")},
			contents: []string{"2"}, want: map[string]string{"mods/a.jar": "2"}},
		{name: "contents in order, also past what is not needed", have: map[string]string{"b": "bb"},
			changes:  []world.Change{put(t, "a", "aaa", "old"), put(t, "b", "bb", ""), put(t, "c", "", ""), put(t, "d", "dddd", "")},
			contents: []string{"aaa", "bb", "", "dddd"}, want: map[string]string{"b": "bb", "c": "", "d": "dddd"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := inWorld(t, tt.have)
			for _, when := range []string{"once", "again"} { // the second time as after a crash before the marker
				if err := apply(t, dir, tt.changes, tt.contents...); err != nil {
					t.Fatalf("%s: %v", when, err)
				}
				if got := filesIn(t, dir); !maps.Equal(got, tt.want) {
					t.Errorf("%s: the world has %q, want %q", when, got, tt.want)
				}
				if packVersion(dir) != "newversi" {
					t.Errorf("%s: the marker is %q, want the version", when, packVersion(dir))
				}
			}
		})
	}
}

// What a server's owner sets, and what its players built, is never the
// pack's again, whatever the pack says it had there.
func TestApplyNeverTouches(t *testing.T) {
	kept := map[string]string{
		"server.properties": "old", "ops.json": "old", "whitelist.json": "old", "eula.txt": "old", "world/level.dat": "old", "world/region/r.mca": "old",
		"world/datapacks/p.zip": "old",
	}
	dir := inWorld(t, kept)
	var changes []world.Change
	var contents []string
	for name := range kept {
		changes, contents = append(changes, put(t, name, "new", "old"), drop(t, name, "old")), append(contents, "new")
	}
	// A world that isn't there either: a map the owner removed, or renamed.
	changes, contents = append(changes, put(t, "map/level.dat", "new", ""), put(t, "map/region/r.mca", "new", "")), append(contents, "new", "new")
	if err := apply(t, dir, changes, contents...); err != nil {
		t.Fatal(err)
	}
	kept["world/datapacks/p.zip"] = "new"
	if got := filesIn(t, dir); !maps.Equal(got, kept) {
		t.Errorf("the world has %q, want %q", got, kept)
	}
}

func TestApplyRefuses(t *testing.T) {
	have := map[string]string{"a": "old", "dir/b": "b"}
	tests := []struct {
		name     string
		changes  []world.Change
		contents []string
		want     error // nil for any
	}{
		{name: "a name of cblstk's", changes: []world.Change{put(t, "x", "x", ""), drop(t, "dir/"+world.TemplateMarker, "old")}, contents: []string{"x"}, want: nodeapi.ErrInvalidFilePath},
		{name: "its own marker", changes: []world.Change{put(t, world.ModpackMarker, "x", "")}, contents: []string{"x"}, want: nodeapi.ErrInvalidFilePath},
		{name: "the server's folder", changes: []world.Change{{Sum: sum512("x"), Size: 1}}, contents: []string{"x"}, want: nodeapi.ErrInvalidFilePath},
		{name: "a folder in the way", changes: []world.Change{put(t, "x/y", "x", ""), put(t, "dir", "x", "")}, contents: []string{"x", "x"}, want: nodeapi.ErrNotFile},
		{name: "a file for a folder", changes: []world.Change{put(t, "a", "x", "old"), put(t, "a/b", "x", "")}, contents: []string{"x", "x"}, want: nodeapi.ErrNotFolder},
		{name: "another content", changes: []world.Change{put(t, "a", "new", "old"), put(t, "n/x", "x", "")}, contents: []string{"new", "y"}},
		{name: "content cut short", changes: []world.Change{put(t, "a", "new", "old"), put(t, "n/x", "xyz", "")}, contents: []string{"new", "x"}},
		{name: "more than its files", changes: []world.Change{put(t, "a", "new", "old")}, contents: []string{"new", "x"}},
		{name: "a negative size", changes: []world.Change{{Path: filePath(t, "a"), Sum: sum512(""), Size: -1}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := inWorld(t, have)
			err := apply(t, dir, tt.changes, tt.contents...)
			if err == nil || tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("apply: %v, want %v", err, tt.want)
			}
			if got := filesIn(t, dir); !maps.Equal(got, have) || packVersion(dir) != "" {
				t.Errorf("the world has %q and marker %q, want nothing changed", got, packVersion(dir))
			}
		})
	}
	for name, content := range map[string]string{"nothing": "", "no list": "x\n", "a list cut short": "100\n{}", "a huge list": "99999999999\n{}", "no JSON": "2\nxx"} {
		if err := world.Do(openRoot(t, inWorld(t, have)), world.Request{Op: world.OpApply}, strings.NewReader(content), noSink); err == nil {
			t.Errorf("%s: applied", name)
		}
	}
	if err := world.Do(openRoot(t, inWorld(t, have)), world.Request{Op: world.OpApply, Running: true}, strings.NewReader(""), noSink); !errors.Is(err, nodeapi.ErrRunning) {
		t.Errorf("while the server runs: %v, want ErrRunning", err)
	}
}

func TestApplyFollowsNoLink(t *testing.T) {
	outside := inWorld(t, map[string]string{"secret": "old"})
	dir := inWorld(t, map[string]string{"a": "x"})
	symlink(t, outside, filepath.Join(dir, "config"))
	symlink(t, filepath.Join(outside, "secret"), filepath.Join(dir, "link"))
	for _, c := range []world.Change{put(t, "config/secret", "new", "old"), put(t, "link", "new", "old")} {
		if err := apply(t, dir, []world.Change{c}, "new"); err == nil {
			t.Errorf("%s: written through a link", c.Path)
		}
	}
	if err := apply(t, dir, []world.Change{drop(t, "config/secret", "old"), drop(t, "link", "old")}); err != nil {
		t.Errorf("nothing of the pack's to remove: %v", err)
	}
	if got := filesIn(t, outside); got["secret"] != "old" || len(got) != 1 {
		t.Errorf("outside the world: %q", got)
	}
}

// The marker goes where the world goes, and is its reader's only way to know
// the pack's version: nobody can change it through the file manager.
func TestModpackMarker(t *testing.T) {
	dir := inWorld(t, map[string]string{"a": "x"})
	if err := apply(t, dir, nil); err != nil {
		t.Fatal(err)
	}
	at := filePath(t, world.ModpackMarker)
	if got, err := do(t, dir, world.Request{Op: world.OpRead, Path: at}, ""); err != nil || got != "newversi" {
		t.Errorf("read = %q, %v", got, err)
	}
	for _, req := range []world.Request{{Op: world.OpWrite, Path: at, Rule: nodeapi.WriteRule{Replace: true}}, {Op: world.OpRemove, Path: at}, {Op: world.OpMove, Path: filePath(t, "a"), To: at}} {
		if _, err := do(t, dir, req, "x"); !errors.Is(err, nodeapi.ErrInvalidFilePath) {
			t.Errorf("%s: %v, want ErrInvalidFilePath", req.Op, err)
		}
	}
	if l, err := list(t, dir, ""); err != nil || len(l.Entries) != 1 {
		t.Errorf("list = %+v, %v; want only a", l, err)
	}

	r, w := io.Pipe()
	go func() { _ = w.CloseWithError(world.Pack(openRoot(t, dir), w, nil)) }()
	restored := t.TempDir()
	if err := world.Restore(r, openRoot(t, restored)); err != nil {
		t.Fatal(err)
	}
	if packVersion(restored) != "newversi" {
		t.Errorf("a restored backup has the marker %q", packVersion(restored))
	}
}
