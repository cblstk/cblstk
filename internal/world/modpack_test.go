package world

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// aPack is an archive with these entries: a name, or a pair of a name and a mode.
// Each holds its own name.
func aPack(t testing.TB, entries ...any) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range entries {
		hdr := &zip.FileHeader{Method: zip.Deflate}
		switch e := e.(type) {
		case string:
			hdr.Name = e
		case [2]any:
			hdr.Name = e[0].(string)
			hdr.SetMode(e[1].(fs.FileMode))
		}
		f, err := w.CreateHeader(hdr)
		if err == nil && !strings.HasSuffix(hdr.Name, "/") {
			_, err = f.Write([]byte(hdr.Name))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func overrides(pack []byte) ([]Override, error) {
	return Overrides(bytes.NewReader(pack), int64(len(pack)), "server.jar", nodeapi.MaxPackFiles)
}

// TestOverrides: a server gets what is for everyone, then what is for
// servers, which so has the last word.
func TestOverrides(t *testing.T) {
	list, err := overrides(aPack(t, "modrinth.index.json", "server-overrides/config/a.toml", "overrides/", "overrides/config/", "overrides/config/a.toml",
		"overrides/server.jar.txt", "client-overrides/options.txt", "overrides/eula.txt", "overrides/config/eula.txt", "readme.md"))
	if err != nil {
		t.Fatalf("Overrides: %v", err)
	}
	var got []string
	for _, o := range list {
		r, err := o.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Close()
		got = append(got, o.Path.String()+"="+string(content))
	}
	want := "config/a.toml=overrides/config/a.toml server.jar.txt=overrides/server.jar.txt config/eula.txt=overrides/config/eula.txt config/a.toml=server-overrides/config/a.toml"
	if strings.Join(got, " ") != want {
		t.Errorf("Overrides = %q, want %q", got, want)
	}
}

func TestOverridesRefuses(t *testing.T) {
	many := make([]any, nodeapi.MaxPackFiles+1)
	for i := range many {
		many[i] = fmt.Sprintf("overrides/%d", i)
	}
	good := aPack(t, "overrides/a")
	tests := []struct {
		name string
		give []byte
		want string // what the error says
	}{
		{name: "no archive", give: []byte("not a zip"), want: "zip"},
		{name: "one cut short", give: good[:len(good)-5], want: "zip"},
		{name: "a file outside", give: aPack(t, "overrides/../a"), want: "../a"},
		{name: "a file in a folder of the jar's name", give: aPack(t, "overrides/server.jar/a", "a"), want: "server.jar"},
		{name: "a file of the server's jar", give: aPack(t, "overrides/a", "server-overrides/server.jar"), want: "server.jar"},
		{name: "a file further outside", give: aPack(t, "server-overrides/config/../../../a"), want: "../a"},
		{name: "an absolute path", give: aPack(t, "overrides//etc/a"), want: "/etc/a"},
		{name: "a folder outside", give: aPack(t, "overrides/../a/"), want: "../a"},
		{name: "backslashes", give: aPack(t, `overrides\config\a.toml`), want: `overrides\\config`},
		{name: "a link", give: aPack(t, [2]any{"overrides/a", fs.ModeSymlink | 0o777}), want: "overrides/a"},
		{name: "a device", give: aPack(t, [2]any{"overrides/a", fs.ModeDevice | 0o666}), want: "overrides/a"},
		{name: "cblstk's marker", give: aPack(t, "overrides/"+InstalledMarker), want: InstalledMarker},
		{name: "a folder of cblstk's", give: aPack(t, "overrides/a"+PartSuffix+"/b"), want: PartSuffix},
		{name: "too many files", give: aPack(t, many...), want: "20000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := overrides(tt.give); err == nil || got != nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Overrides = %d files, %v; want an error with %q", len(got), err, tt.want)
			}
		})
	}
}

// endless is an archive's reader that counts what is read of it.
type endless struct {
	io.ReaderAt
	read int64
}

func (e *endless) ReadAt(p []byte, off int64) (int, error) {
	n, err := e.ReaderAt.ReadAt(p, off)
	e.read += int64(n)
	return n, err
}

// TestOverridesReadsOnlySoMuch: an archive that is all directory would take
// many times its size in memory. Reading the files has no such limit.
func TestOverridesReadsOnlySoMuch(t *testing.T) {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for i := range maxDirectory/(1<<16) + 2 {
		if _, err := w.CreateHeader(&zip.FileHeader{Name: fmt.Sprint(i), Extra: make([]byte, 1<<16-1)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r := &endless{ReaderAt: bytes.NewReader(b.Bytes())}
	if _, err := Overrides(r, int64(b.Len()), "server.jar", 1); !errors.Is(err, errDirectory) {
		t.Errorf("Overrides: %v, want %v", err, errDirectory)
	}
	if r.read > maxDirectory {
		t.Errorf("it read %d bytes, want at most %d", r.read, maxDirectory)
	}

	b.Reset()
	w = zip.NewWriter(&b)
	f, err := w.CreateHeader(&zip.FileHeader{Name: "overrides/big", Method: zip.Store})
	if err == nil {
		_, err = f.Write(make([]byte, maxDirectory+1))
	}
	if err = errors.Join(err, w.Close()); err != nil {
		t.Fatal(err)
	}
	list, err := overrides(b.Bytes())
	if err != nil || len(list) != 1 {
		t.Fatalf("Overrides = %v, %v", list, err)
	}
	big, err := list[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	if n, err := io.Copy(io.Discard, big); err != nil || n != maxDirectory+1 {
		t.Errorf("a big file has %d bytes, %v", n, err)
	}
}

func FuzzOverrides(f *testing.F) {
	f.Add(aPack(f, "overrides/a", "server-overrides/b/c", "overrides/../d"))
	f.Fuzz(func(t *testing.T, pack []byte) {
		list, err := overrides(pack)
		if err != nil {
			return
		}
		for _, o := range list {
			if again, err := nodeapi.ParseFilePath(o.Path.String()); err != nil || again != o.Path || o.Path.IsRoot() || TakenPath(o.Path, "server.jar") {
				t.Errorf("a file at %q", o.Path)
			}
		}
	})
}
