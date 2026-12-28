package world_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// file is one regular file of a test world.
type file struct {
	content string
	mode    fs.FileMode
}

// writeWorld creates files (slash path: file) under dir, and the
// directories they need with mode 0755.
func writeWorld(t *testing.T, dir string, files map[string]file) {
	t.Helper()
	for name, f := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(f.content), f.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, f.mode); err != nil {
			t.Fatal(err)
		}
	}
}

// readWorld returns every entry under dir by slash path: a regular file as
// its content and mode, a directory as "<dir>" and its mode, anything else
// as "<other>".
func readWorld(t *testing.T, dir string) map[string]file {
	t.Helper()
	tree := map[string]file{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		info, err := d.Info()
		if err != nil {
			return err
		}
		f := file{mode: info.Mode().Perm()}
		switch {
		case d.IsDir():
			f.content = "<dir>"
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			f.content = string(data)
		default:
			f.content, f.mode = "<other>", 0
		}
		tree[filepath.ToSlash(rel)] = f
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func wantWorld(t *testing.T, dir string, want map[string]file) {
	t.Helper()
	got := readWorld(t, dir)
	for name, f := range want {
		if got[name] != f {
			t.Errorf("%s = %+v, want %+v", name, got[name], f)
		}
	}
	for name, f := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("unexpected %s (%+v)", name, f)
		}
	}
}

func openRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func pack(t *testing.T, dir string, log *slog.Logger) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	if err := world.Pack(openRoot(t, dir), &b, log); err != nil {
		t.Fatalf("Pack: %v", err)
	}
	return &b
}

func discard() *slog.Logger { return slog.New(slog.DiscardHandler) }

// marker is the template marker as a restored world holds it, under
// umask022.
var marker = file{content: "", mode: 0o644}

// umask022 sets the umask the marker's mode and the test worlds' directory
// modes assume, until the test ends.
func umask022(t *testing.T) {
	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })
}

func TestPackThenRestoreRoundTrips(t *testing.T) {
	umask022(t)
	src := t.TempDir()
	writeWorld(t, src, map[string]file{
		"server.jar":                {"jar", 0o644},
		"server.properties":         {"rcon.password=x\n", 0o600},
		"start.sh":                  {"#!/bin/sh\n", 0o755},
		"shared.txt":                {"the group writes it", 0o664},
		"world/level.dat":           {"level", 0o644},
		"world/region/r.0.0.mca":    {strings.Repeat("r", 100_000), 0o644},
		"world/datapacks/empty.txt": {"", 0o644},
	})
	for dir, perm := range map[string]fs.FileMode{"private": 0o700, "group": 0o775} {
		if err := os.Mkdir(filepath.Join(src, dir), perm); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(src, dir), perm); err != nil {
			t.Fatal(err)
		}
	}
	mtime := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(src, "world/level.dat"), mtime, mtime); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()

	if err := world.Restore(pack(t, src, discard()), openRoot(t, dst)); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	wantWorld(t, dst, map[string]file{
		"server.jar":                {"jar", 0o644},
		"server.properties":         {"rcon.password=x\n", 0o600},
		"start.sh":                  {"#!/bin/sh\n", 0o755},
		"shared.txt":                {"the group writes it", 0o664},
		"world":                     {"<dir>", 0o755},
		"world/level.dat":           {"level", 0o644},
		"world/region":              {"<dir>", 0o755},
		"world/region/r.0.0.mca":    {strings.Repeat("r", 100_000), 0o644},
		"world/datapacks":           {"<dir>", 0o755},
		"world/datapacks/empty.txt": {"", 0o644},
		"private":                   {"<dir>", 0o700},
		"group":                     {"<dir>", 0o775},
		world.TemplateMarker:        marker,
	})
	info, err := os.Stat(filepath.Join(dst, "world/level.dat"))
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(mtime) {
		t.Errorf("level.dat mtime = %v, want %v", info.ModTime(), mtime)
	}
}

func TestPackSkipsLocksMarkersPartFilesAndLinks(t *testing.T) {
	umask022(t)
	src := t.TempDir()
	writeWorld(t, src, map[string]file{
		"server.jar":                         {"jar", 0o644},
		"world/session.lock":                 {"lock", 0o644},
		"world_nether/session.lock":          {"lock", 0o644},
		world.TemplateMarker:                 {"", 0o644},
		world.InstalledMarker:                {"installer.jar", 0o644},
		"mods/a.jar" + world.PartSuffix:      {"half", 0o644},
		"half" + world.PartSuffix + "/f.txt": {"inside a part dir", 0o644},
	})
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "world/passwd")); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	dst := t.TempDir()

	err := world.Restore(pack(t, src, slog.New(slog.NewTextHandler(&logged, nil))), openRoot(t, dst))
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}

	wantWorld(t, dst, map[string]file{
		"server.jar":         {"jar", 0o644},
		"world":              {"<dir>", 0o755},
		"world_nether":       {"<dir>", 0o755},
		"mods":               {"<dir>", 0o755},
		world.TemplateMarker: marker,
	})
	if lines := strings.Split(strings.TrimSpace(logged.String()), "\n"); len(lines) != 1 || !strings.Contains(lines[0], "world/passwd") {
		t.Errorf("log = %q, want one line, naming the skipped symlink", logged.String())
	}
}

func TestRestoreEmptiesTheWorldFirst(t *testing.T) {
	umask022(t)
	src, dst := t.TempDir(), t.TempDir()
	writeWorld(t, src, map[string]file{"world/level.dat": {"backed up", 0o644}})
	writeWorld(t, dst, map[string]file{
		"world/level.dat":           {"newer", 0o644},
		"world/region/r.0.0.mca":    {"newer region", 0o644},
		"mods/added-since.jar":      {"mod", 0o644},
		world.TemplateMarker:        {"", 0o644},
		"x" + world.PartSuffix:      {"half", 0o644},
		"config/x.toml":             {"x = 1", 0o644},
		"world/datapacks/empty.txt": {"", 0o644},
	})
	if err := os.Symlink("/etc", filepath.Join(dst, "etc")); err != nil {
		t.Fatal(err)
	}

	if err := world.Restore(pack(t, src, discard()), openRoot(t, dst)); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	wantWorld(t, dst, map[string]file{
		"world":              {"<dir>", 0o755},
		"world/level.dat":    {"backed up", 0o644},
		world.TemplateMarker: marker,
	})
	if _, err := os.Stat("/etc/passwd"); err != nil {
		t.Errorf("the symlink's target was touched: %v", err)
	}
}

// tarEntry is one entry of a hand-made archive.
type tarEntry struct {
	name     string
	typeflag byte
	content  string
	linkname string
}

// tarStream returns entries as a tar stream, as a backup that does not
// follow the rules might hold them.
func tarStream(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Typeflag: e.typeflag, Linkname: e.linkname, Mode: 0o644, Format: tar.FormatPAX}
		if e.typeflag == tar.TypeReg {
			hdr.Size = int64(len(e.content))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.content[:hdr.Size])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func gzipped(t *testing.T, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	if _, err := gz.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// corrupt flips a bit of the gzip trailer's checksum.
func corrupt(data []byte) []byte {
	out := bytes.Clone(data)
	out[len(out)-8] ^= 1
	return out
}

func TestRestoreRefusesABadBackup(t *testing.T) {
	level := tarEntry{name: "level.dat", typeflag: tar.TypeReg, content: "level"}
	tests := []struct {
		name  string
		give  func(t *testing.T) []byte
		alone bool // only Restore can tell
	}{
		{name: "a symlink", give: func(t *testing.T) []byte {
			return gzipped(t, tarStream(t, level, tarEntry{name: "link", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}))
		}},
		{name: "a hard link", give: func(t *testing.T) []byte {
			return gzipped(t, tarStream(t, level, tarEntry{name: "hard", typeflag: tar.TypeLink, linkname: "level.dat"}))
		}},
		{name: "a fifo", give: func(t *testing.T) []byte {
			return gzipped(t, tarStream(t, level, tarEntry{name: "fifo", typeflag: tar.TypeFifo}))
		}},
		{name: "a path outside", give: func(t *testing.T) []byte {
			return gzipped(t, tarStream(t, level, tarEntry{name: "../escape", typeflag: tar.TypeReg, content: "x"}))
		}},
		{name: "an absolute path", give: func(t *testing.T) []byte {
			return gzipped(t, tarStream(t, level, tarEntry{name: "/escape", typeflag: tar.TypeReg, content: "x"}))
		}},
		{name: "the marker", give: func(t *testing.T) []byte {
			return gzipped(t, tarStream(t, level, tarEntry{name: world.TemplateMarker, typeflag: tar.TypeReg}))
		}},
		{name: "a part file", give: func(t *testing.T) []byte {
			return gzipped(t, tarStream(t, level, tarEntry{name: "a" + world.PartSuffix, typeflag: tar.TypeReg}))
		}},
		{name: "a file in a missing directory", alone: true, give: func(t *testing.T) []byte {
			return gzipped(t, tarStream(t, level, tarEntry{name: "region/r.0.0.mca", typeflag: tar.TypeReg, content: "r"}))
		}},
		{name: "a tar stream not gzipped", give: func(t *testing.T) []byte { return tarStream(t, level) }},
		{name: "gzip but not tar", give: func(t *testing.T) []byte {
			return gzipped(t, []byte(strings.Repeat("not a tar stream ", 100)))
		}},
		{name: "a cut archive", give: func(t *testing.T) []byte {
			data := gzipped(t, tarStream(t, level))
			return data[:len(data)/2]
		}},
		{name: "a bad checksum", give: func(t *testing.T) []byte { return corrupt(gzipped(t, tarStream(t, level))) }},
		{name: "a long tail after the tar stream", give: func(t *testing.T) []byte {
			return gzipped(t, append(tarStream(t, level), make([]byte, 1<<20)...))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := t.TempDir()
			dst := filepath.Join(parent, "world")
			if err := os.Mkdir(dst, 0o755); err != nil {
				t.Fatal(err)
			}

			if err := world.Restore(bytes.NewReader(tt.give(t)), openRoot(t, dst)); err == nil {
				t.Error("Restore: no error")
			}
			if err := world.Check(bytes.NewReader(tt.give(t))); (err == nil) != tt.alone {
				t.Errorf("Check: %v", err)
			}

			got := readWorld(t, parent)
			if _, ok := got["world/"+world.TemplateMarker]; ok {
				t.Error("a refused backup left the marker")
			}
			if _, ok := got["escape"]; ok {
				t.Error("a refused backup wrote outside the world")
			}
		})
	}
}

func TestRestoreAcceptsTheTailOfAPaddedTar(t *testing.T) {
	umask022(t)
	// GNU tar pads its stream to a 10 KiB record.
	padded := append(tarStream(t, tarEntry{name: "level.dat", typeflag: tar.TypeReg, content: "level"}), make([]byte, 10240)...)
	dst := t.TempDir()

	if err := world.Check(bytes.NewReader(gzipped(t, padded))); err != nil {
		t.Errorf("Check: %v", err)
	}
	if err := world.Restore(bytes.NewReader(gzipped(t, padded)), openRoot(t, dst)); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	wantWorld(t, dst, map[string]file{"level.dat": {"level", 0o644}, world.TemplateMarker: marker})
}

// What Check has read is all there is: whoever stores it meanwhile has it whole,
// and an error at its very end is not lost.
func TestCheckReadsToTheEnd(t *testing.T) {
	give := gzipped(t, tarStream(t, tarEntry{name: "level.dat", typeflag: tar.TypeReg, content: "level"}))
	var stored bytes.Buffer
	if err := world.Check(io.TeeReader(bytes.NewReader(give), &stored)); err != nil || !bytes.Equal(stored.Bytes(), give) {
		t.Errorf("Check read %d of %d bytes, %v", stored.Len(), len(give), err)
	}
	broken := errors.New("broken")
	if err := world.Check(io.MultiReader(bytes.NewReader(give), iotest.ErrReader(broken))); !errors.Is(err, broken) {
		t.Errorf("Check = %v, want the error at the end", err)
	}
}

func TestPackReportsAWorldItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	src := t.TempDir()
	writeWorld(t, src, map[string]file{"server.properties": {"x", 0o000}})

	if err := world.Pack(openRoot(t, src), io.Discard, discard()); err == nil {
		t.Error("Pack: no error")
	}
}

func TestEntryName(t *testing.T) {
	tests := []struct {
		name     string
		typeflag byte
		want     string // "" for a refused entry
	}{
		{name: "world/level.dat", typeflag: tar.TypeReg, want: "world/level.dat"},
		{name: "world/", typeflag: tar.TypeDir, want: "world"},
		{name: "./", typeflag: tar.TypeDir},
		{name: ".", typeflag: tar.TypeReg},
		{name: "../escape", typeflag: tar.TypeReg},
		{name: "world/../../escape", typeflag: tar.TypeReg},
		{name: "/etc/passwd", typeflag: tar.TypeReg},
		{name: "world//level.dat", typeflag: tar.TypeReg},
		{name: world.TemplateMarker, typeflag: tar.TypeReg},
		{name: "a.jar" + world.PartSuffix, typeflag: tar.TypeReg},
		{name: "link", typeflag: tar.TypeSymlink},
	}
	for _, tt := range tests {
		got, err := world.EntryName(&tar.Header{Name: tt.name, Typeflag: tt.typeflag})
		if got != tt.want || (err == nil) != (tt.want != "") {
			t.Errorf("EntryName(%q, %q) = %q, %v; want %q", tt.name, tt.typeflag, got, err, tt.want)
		}
	}
}

func TestAddReportsWhatItWrote(t *testing.T) {
	src := t.TempDir()
	writeWorld(t, src, map[string]file{"world/level.dat": {"level", 0o644}})
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "passwd")); err != nil {
		t.Fatal(err)
	}
	root := openRoot(t, src)
	tests := []struct {
		name      string
		want      bool
		wantEntry string // the name in the archive, "" for none
	}{
		{name: "world", want: true, wantEntry: "world/"},
		{name: "world/level.dat", want: true, wantEntry: "world/level.dat"},
		{name: "passwd"},
	}
	for _, tt := range tests {
		info, err := root.Lstat(tt.name)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		tw := tar.NewWriter(&b)

		added, err := world.Add(tw, root, tt.name, info)

		if err != nil || added != tt.want {
			t.Errorf("Add(%s) = %t, %v; want %t", tt.name, added, err, tt.want)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		hdr, err := tar.NewReader(&b).Next()
		if got := ""; err == nil {
			got = hdr.Name
			if got != tt.wantEntry {
				t.Errorf("Add(%s) wrote %q, want %q", tt.name, got, tt.wantEntry)
			}
		} else if tt.wantEntry != "" {
			t.Errorf("Add(%s) wrote nothing, want %q", tt.name, tt.wantEntry)
		}
	}
}

func TestAddReportsAFailure(t *testing.T) {
	src := t.TempDir()
	writeWorld(t, src, map[string]file{"level.dat": {"level", 0o644}})
	root := openRoot(t, src)
	info, err := root.Lstat("level.dat")
	if err != nil {
		t.Fatal(err)
	}
	closed := tar.NewWriter(io.Discard)
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		tw   *tar.Writer
		file string
	}{
		{name: "the archive is closed", tw: closed, file: "level.dat"},
		{name: "the file is gone", tw: tar.NewWriter(io.Discard), file: "gone.dat"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if added, err := world.Add(tt.tw, root, tt.file, info); added || err == nil {
				t.Errorf("Add = %t, %v; want false and an error", added, err)
			}
		})
	}
}

func TestCopyFileReplacesALeftoverPartFile(t *testing.T) {
	umask022(t)
	dir := t.TempDir()
	writeWorld(t, dir, map[string]file{
		"level.dat":                    {"old", 0o644},
		"level.dat" + world.PartSuffix: {"a copy a crash cut short", 0o600},
	})
	mtime := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	if err := world.CopyFile(openRoot(t, dir), "level.dat", 0o664, mtime, strings.NewReader("new")); err != nil {
		t.Fatalf("CopyFile: %v", err)
	}

	wantWorld(t, dir, map[string]file{"level.dat": {"new", 0o664}})
}
