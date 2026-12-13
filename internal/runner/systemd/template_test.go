package systemd

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// jar is the jar file name every test template holds.
const jar = "server.jar"

// writeFiles creates files (path relative to dir: content) with mode 0644,
// and the directories they need.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// newTemplate returns a template dir holding files and an empty world dir.
func newTemplate(t *testing.T, files map[string]string) (template, world string) {
	t.Helper()
	template, world = t.TempDir(), t.TempDir()
	writeFiles(t, template, files)
	return template, world
}

// readTree returns every regular file under dir, by slash path, with its
// content; symlinks and other files show as "<symlink>" and "<other>".
func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			tree[filepath.ToSlash(rel)] = "<symlink>"
		case d.Type().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			tree[filepath.ToSlash(rel)] = string(data)
		default:
			tree[filepath.ToSlash(rel)] = "<other>"
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func copyTemplate(t *testing.T, template, world string) {
	t.Helper()
	if err := CopyTemplate(template, world, jar); err != nil {
		t.Fatalf("CopyTemplate: %v", err)
	}
}

func wantTree(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	got := readTree(t, dir)
	for name, content := range want {
		if got[name] != content {
			t.Errorf("%s = %q, want %q", name, got[name], content)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("unexpected %s (%q)", name, got[name])
		}
	}
}

func TestCopyTemplateFirstStart(t *testing.T) {
	template, world := newTemplate(t, map[string]string{
		jar:               "jar v1",
		"eula.txt":        "eula=true\n",
		"mods/a.jar":      "mod a",
		"config/x/y.toml": "y = 1\n",
	})
	if err := os.Mkdir(filepath.Join(template, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	copyTemplate(t, template, world)

	wantTree(t, world, map[string]string{
		jar:               "jar v1",
		"eula.txt":        "eula=true\n",
		"mods/a.jar":      "mod a",
		"config/x/y.toml": "y = 1\n",
		templateMarker:    "",
	})
	if info, err := os.Stat(filepath.Join(world, "empty")); err != nil || !info.IsDir() {
		t.Errorf("empty template directory not copied: %v", err)
	}
}

func TestCopyTemplateKeepsPermissions(t *testing.T) {
	template, world := newTemplate(t, map[string]string{jar: "jar", "run.sh": "#!/bin/sh\n", "private": "p"})
	for name, mode := range map[string]os.FileMode{"run.sh": 0o755, "private": 0o600} {
		if err := os.Chmod(filepath.Join(template, name), mode); err != nil {
			t.Fatal(err)
		}
	}

	copyTemplate(t, template, world)

	for name, want := range map[string]os.FileMode{"run.sh": 0o755, "private": 0o600, jar: 0o644} {
		info, err := os.Stat(filepath.Join(world, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode = %v, want %v", name, got, want)
		}
	}
}

func TestCopyTemplateSkipsWhatIsNotAFileOrDirectory(t *testing.T) {
	template, world := newTemplate(t, map[string]string{jar: "jar", "real/file": "f"})
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{"secret": "s"})
	links := map[string]string{
		"file-link": filepath.Join(outside, "secret"),
		"dir-link":  outside,
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(template, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(template, "fifo"), 0o644); err != nil {
		t.Fatal(err)
	}

	copyTemplate(t, template, world)

	wantTree(t, world, map[string]string{jar: "jar", "real/file": "f", templateMarker: ""})
}

func TestCopyTemplateNeverOverwritesTheWorld(t *testing.T) {
	template, world := newTemplate(t, map[string]string{
		jar:                 "jar",
		"server.properties": "template properties",
		"eula.txt":          "eula=true\n",
		"mods/a.jar":        "mod a",
		"world":             "a file in the template",
	})
	writeFiles(t, world, map[string]string{
		"server.properties": "the server's own properties",
		"mods":              "a file where the template has a directory",
		"world/level.dat":   "the server's world",
	})

	copyTemplate(t, template, world)

	wantTree(t, world, map[string]string{
		jar:                 "jar",
		"server.properties": "the server's own properties",
		"eula.txt":          "eula=true\n",
		"mods":              "a file where the template has a directory",
		"world/level.dat":   "the server's world",
		templateMarker:      "",
	})
}

func TestCopyTemplateOnlyOnce(t *testing.T) {
	template, world := newTemplate(t, map[string]string{jar: "jar", "eula.txt": "eula=true\n", "mods/a.jar": "mod a"})
	copyTemplate(t, template, world)

	// The server deletes a mod and the template gains a file: neither comes
	// back into the world.
	if err := os.Remove(filepath.Join(world, "mods/a.jar")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, template, map[string]string{"mods/b.jar": "mod b"})
	copyTemplate(t, template, world)

	wantTree(t, world, map[string]string{jar: "jar", "eula.txt": "eula=true\n", templateMarker: ""})
}

func TestCopyTemplateFinishesAnInterruptedCopy(t *testing.T) {
	template, world := newTemplate(t, map[string]string{jar: "jar", "eula.txt": "eula=true\n", "mods/a.jar": "mod a"})
	// A copy that stopped halfway: one file done, one half-written, no marker.
	writeFiles(t, world, map[string]string{"eula.txt": "eula=true\n", "mods/a.jar" + partSuffix: "mo"})

	copyTemplate(t, template, world)

	wantTree(t, world, map[string]string{jar: "jar", "eula.txt": "eula=true\n", "mods/a.jar": "mod a", templateMarker: ""})
}

// setMtime gives path the modification time at.
func setMtime(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestCopyTemplateUpdatesTheJar(t *testing.T) {
	v1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	v2 := v1.Add(time.Hour)
	tests := []struct {
		name    string
		content string // the template's jar after the first copy
		mtime   time.Time
		want    string // the world's jar after the second copy
	}{
		{name: "unchanged", content: "jar v1", mtime: v1, want: "jar v1"},
		{name: "newer", content: "jar v2", mtime: v2, want: "jar v2"},
		{name: "older", content: "jar v0", mtime: v1.Add(-time.Hour), want: "jar v0"},
		{name: "other size, same time", content: "jar v1.1", mtime: v1, want: "jar v1.1"},
		// Size and time decide, not content: a jar with both unchanged is
		// not read again.
		{name: "same size and time", content: "jar vX", mtime: v1, want: "jar v1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			template, world := newTemplate(t, map[string]string{jar: "jar v1"})
			setMtime(t, filepath.Join(template, jar), v1)
			copyTemplate(t, template, world)

			writeFiles(t, template, map[string]string{jar: tt.content})
			setMtime(t, filepath.Join(template, jar), tt.mtime)
			copyTemplate(t, template, world)

			wantTree(t, world, map[string]string{jar: tt.want, templateMarker: ""})
			info, err := os.Stat(filepath.Join(world, jar))
			if err != nil {
				t.Fatal(err)
			}
			if tt.want == tt.content && !info.ModTime().Equal(tt.mtime) {
				t.Errorf("world jar mtime = %v, want the template's %v", info.ModTime(), tt.mtime)
			}
		})
	}
}

func TestCopyTemplateReplacesAJarSymlink(t *testing.T) {
	template, world := newTemplate(t, map[string]string{jar: "jar v2"})
	copyTemplate(t, template, world)
	// The server replaces its jar with a link to a file elsewhere.
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{"target": "not to be written"})
	if err := os.Remove(filepath.Join(world, jar)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "target"), filepath.Join(world, jar)); err != nil {
		t.Fatal(err)
	}

	copyTemplate(t, template, world)

	wantTree(t, world, map[string]string{jar: "jar v2", templateMarker: ""})
	wantTree(t, outside, map[string]string{"target": "not to be written"})
}

func TestCopyTemplateRefusesABadJar(t *testing.T) {
	tests := []struct {
		name string
		jar  string
	}{
		{name: "missing", jar: "other.jar"},
		{name: "a path", jar: "mods/a.jar"},
		{name: "outside", jar: "../server.jar"},
		{name: "empty", jar: ""},
		{name: "a directory", jar: "mods"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			template, world := newTemplate(t, map[string]string{jar: "jar", "mods/a.jar": "mod a"})
			err := CopyTemplate(template, world, tt.jar)
			if !errors.Is(err, runner.ErrInvalidSpec) {
				t.Errorf("CopyTemplate(jar %q) = %v, want ErrInvalidSpec", tt.jar, err)
			}
			wantTree(t, world, map[string]string{})
		})
	}
}

func TestCopyTemplateMissingDirectories(t *testing.T) {
	template, world := newTemplate(t, map[string]string{jar: "jar"})
	missing := filepath.Join(t.TempDir(), "missing")
	if err := CopyTemplate(missing, world, jar); err == nil {
		t.Error("CopyTemplate from a missing template: no error")
	}
	if err := CopyTemplate(template, missing, jar); err == nil {
		t.Error("CopyTemplate into a missing world: no error")
	}
}

// chmod sets path's mode, and gives the directory back its write bit when
// the test ends, so its temporary directory can be removed.
func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o755) })
}

func TestCopyTemplateReportsFailures(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	tests := []struct {
		name  string
		setup func(t *testing.T, template, world string)
	}{
		{name: "read-only world on the first start", setup: func(t *testing.T, _, world string) {
			chmod(t, world, 0o555)
		}},
		{name: "read-only world when the jar changed", setup: func(t *testing.T, template, world string) {
			copyTemplate(t, template, world)
			writeFiles(t, template, map[string]string{jar: "jar v2"})
			chmod(t, world, 0o555)
		}},
		{name: "unreadable template file", setup: func(t *testing.T, template, _ string) {
			writeFiles(t, template, map[string]string{"secret": "s"})
			chmod(t, filepath.Join(template, "secret"), 0o000)
		}},
		{name: "unreadable template directory", setup: func(t *testing.T, template, _ string) {
			writeFiles(t, template, map[string]string{"locked/file": "f"})
			chmod(t, filepath.Join(template, "locked"), 0o000)
		}},
		{name: "a directory where the world's jar goes", setup: func(t *testing.T, template, world string) {
			copyTemplate(t, template, world)
			if err := os.Remove(filepath.Join(world, jar)); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, world, map[string]string{jar + "/file": "f"})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			template, world := newTemplate(t, map[string]string{jar: "jar v1", "eula.txt": "eula=true\n"})
			tt.setup(t, template, world)
			if err := CopyTemplate(template, world, jar); err == nil {
				t.Error("CopyTemplate: no error")
			}
		})
	}
}
