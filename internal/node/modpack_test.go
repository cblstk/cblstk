package node

import (
	"archive/zip"
	"bytes"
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
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

const packURL = "https://cdn.modrinth.com/data/5FFgwNNP/versions/YQpPe5Iu/a.mrpack"

func sumOf(content string) string { return fmt.Sprintf("%x", sha512.Sum512([]byte(content))) }

// zipOf is an archive of files, given as name and content in turn.
func zipOf(t *testing.T, files ...string) string {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for i := 0; i < len(files); i += 2 {
		f, err := w.Create(files[i])
		if err == nil {
			_, err = f.Write([]byte(files[i+1]))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// packFixture is an installFixture whose source has a modpack: its archive,
// one mod, and the server's jar.
type packFixture struct {
	*installFixture
	bodies map[string]string // by path; what is not there is 404
	asked  []string          // the paths, by file name
	pack   nodeapi.Modpack
	jar    nodeapi.Download
}

const (
	modPath = "/data/a/versions/b/a.jar"
	jarPath = "/v1/objects/20/server.jar"
)

func newPackFixture(t *testing.T, cfg config, archive string) *packFixture {
	t.Helper()
	f := &packFixture{bodies: map[string]string{
		strings.TrimPrefix(packURL, "https://cdn.modrinth.com"): archive, modPath: "a mod", jarPath: "a jar",
	}}
	f.installFixture = newInstallFixture(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		f.asked = append(f.asked, filepath.Base(r.URL.Path))
		body, ok := f.bodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		serve(body)(w, r)
	})
	f.jar = download(t, jarURL, "server.jar", "")
	f.modAt(t, archive, "mods/more", "a.jar")
	return f
}

// modAt makes f's pack one of archive that has its mod in dir, called name.
func (f *packFixture) modAt(t *testing.T, archive, dir, name string) {
	t.Helper()
	mod, err := nodeapi.ParseContent("https://cdn.modrinth.com"+modPath, name, sumOf("a mod"))
	if err != nil {
		t.Fatal(err)
	}
	mods, err := nodeapi.ParseFilePath(dir)
	if err != nil {
		t.Fatal(err)
	}
	f.pack, err = nodeapi.ParseModpack(packURL, sumOf(archive), []nodeapi.FileInstall{{Content: mod, Dir: mods}})
	if err != nil {
		t.Fatal(err)
	}
}

// installPack runs an install of f's pack to its end and returns how it
// went.
func (f *packFixture) installPack(t *testing.T) nodeapi.LastTask {
	t.Helper()
	f.asked = nil
	if err := f.InstallPack(t.Context(), f.srv, f.jar, f.pack); err != nil {
		t.Fatalf("InstallPack: %v", err)
	}
	last := waitTask(t, f.Local, f.srv.ID).Last
	if last.Task != nodeapi.TaskInstall {
		t.Errorf("last task = %+v, want the install", last)
	}
	return last
}

func TestInstallPack(t *testing.T) {
	f := newPackFixture(t, config{}, zipOf(t, "server-overrides/server.properties", "for a server", "overrides/server.properties", "for all",
		"overrides/config/deep/a.toml", "config", "overrides/eula.txt", "eula=false", "client-overrides/options.txt", "for a player"))
	if last := f.installPack(t); last.Failed {
		t.Fatalf("the install failed: %s", f.logged)
	}
	for name, want := range map[string]string{
		"server.properties": "for a server", "config/deep/a.toml": "config", "mods/more/a.jar": "a mod", "server.jar": "a jar", "eula.txt": "eula=true\n",
	} {
		wantFile(t, filepath.Join(f.srv.Dir, name), want)
	}
	if _, err := os.Stat(filepath.Join(f.srv.Dir, "options.txt")); err == nil {
		t.Error("the server has a file for players")
	}
	if want := []string{"a.mrpack", "a.jar", "server.jar"}; !slices.Equal(f.asked, want) {
		t.Errorf("downloaded %q, want %q: the jar last", f.asked, want)
	}
	if left, _ := filepath.Glob(filepath.Join(f.cfg.backups, "*")); len(left) != 0 {
		t.Errorf("the install left %q", left)
	}
}

// TestInstallPackAgain: once the jar is there, so is the pack, and what the
// server has made of its files since stays.
func TestInstallPackAgain(t *testing.T) {
	f := newPackFixture(t, config{}, zipOf(t, "overrides/config/a.toml", "config"))
	if last := f.installPack(t); last.Failed {
		t.Fatalf("the install failed: %s", f.logged)
	}
	own := filepath.Join(f.srv.Dir, "config/a.toml")
	if err := os.WriteFile(own, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if last := f.installPack(t); last.Failed {
		t.Fatalf("the second install failed: %s", f.logged)
	}
	wantFile(t, own, "changed")
	if want := []string{"server.jar"}; !slices.Equal(f.asked, want) {
		t.Errorf("downloaded %q, want %q", f.asked, want)
	}
}

// TestInstallPackFails: whatever goes wrong, the server gets no jar, so it
// can't start with half a pack, and installing it again puts it right.
func TestInstallPackFails(t *testing.T) {
	good := zipOf(t, "overrides/config/a.toml", "config")
	tests := []struct {
		name    string
		cfg     config
		archive string // "" for good
		break_  func(*packFixture)
		mend    func(*packFixture) // nil: it can't be
		clean   bool               // nothing at all is written
	}{
		{
			name: "the archive is another", clean: true,
			break_: func(f *packFixture) { f.bodies["/data/5FFgwNNP/versions/YQpPe5Iu/a.mrpack"] = "other" },
			mend:   func(f *packFixture) { f.bodies["/data/5FFgwNNP/versions/YQpPe5Iu/a.mrpack"] = good },
		},
		{
			name:   "a mod is another",
			break_: func(f *packFixture) { f.bodies[modPath] = "malware" },
			mend:   func(f *packFixture) { f.bodies[modPath] = "a mod" },
		},
		{
			name:   "a mod is gone",
			break_: func(f *packFixture) { delete(f.bodies, modPath) },
			mend:   func(f *packFixture) { f.bodies[modPath] = "a mod" },
		},
		{
			name:   "the jar is gone",
			break_: func(f *packFixture) { delete(f.bodies, jarPath) },
			mend:   func(f *packFixture) { f.bodies[jarPath] = "a jar" },
		},
		{name: "a file outside the server", archive: zipOf(t, "overrides/a", "a", "overrides/../../out", "out"), clean: true},
		{name: "a file in place of the jar", archive: zipOf(t, "overrides/server.jar", "a"), clean: true},
		{name: "a folder in cblstk's name", archive: zipOf(t, "overrides/"+world.InstalledMarker, "a"), clean: true},
		{name: "a mod in place of the jar", break_: func(f *packFixture) { f.modAt(t, good, "", "server.jar") }, clean: true},
		{name: "a mod in a folder of the jar's name", break_: func(f *packFixture) { f.modAt(t, good, "server.jar", "a.jar") }, clean: true},
		{name: "a mod in cblstk's name", break_: func(f *packFixture) { f.modAt(t, good, world.InstalledMarker, "a.jar") }, clean: true},
		{name: "too many folders", archive: zipOf(t, deepFiles(11)...), clean: true},            // 11 x 2,000
		{name: "too big", cfg: config{packMax: 10}, archive: zipOf(t, "overrides/a", "123456")}, // the mod has 5
		{name: "a full disk", cfg: config{minFree: 100, free: func(string) (uint64, error) { return 99, nil }}, clean: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			archive := tt.archive
			if archive == "" {
				archive = good
			}
			f := newPackFixture(t, tt.cfg, archive)
			if tt.break_ != nil {
				tt.break_(f)
			}
			if last := f.installPack(t); !last.Failed {
				t.Fatal("the install went well")
			}
			if _, err := os.Lstat(filepath.Join(f.srv.Dir, "server.jar")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the server has a jar: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(filepath.Dir(f.cfg.servers), "out")); err == nil {
				t.Error("a file is outside the servers")
			}
			if files, err := os.ReadDir(f.srv.Dir); tt.clean && (err != nil || len(files) != 0) {
				t.Errorf("the server's folder has %v, %v; want nothing", files, err)
			}
			if tt.mend == nil {
				return
			}
			tt.mend(f)
			if last := f.installPack(t); last.Failed {
				t.Fatalf("the install failed again: %s", f.logged)
			}
			wantFile(t, filepath.Join(f.srv.Dir, "mods/more/a.jar"), "a mod")
			wantFile(t, filepath.Join(f.srv.Dir, "config/a.toml"), "config")
			wantFile(t, filepath.Join(f.srv.Dir, "server.jar"), "a jar")
		})
	}
}

// deepFiles are n overrides, for zipOf, each in 2,000 folders of its own.
func deepFiles(n int) []string {
	var files []string
	for i := range n {
		files = append(files, fmt.Sprintf("overrides/%d%s/a", i, strings.Repeat("/a", 1999)), "")
	}
	return files
}

// TestInstallPackAsBigAsAllowed: the limit is for all the files together.
func TestInstallPackAsBigAsAllowed(t *testing.T) {
	f := newPackFixture(t, config{packMax: 10}, zipOf(t, "overrides/a", "12345"))
	if last := f.installPack(t); last.Failed {
		t.Errorf("the install failed: %s", f.logged)
	}
}

func TestInstallPackRefuses(t *testing.T) {
	f := newPackFixture(t, config{}, zipOf(t))
	if err := f.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.InstallPack(t.Context(), f.srv, f.jar, f.pack); !errors.Is(err, ErrClosed) {
		t.Errorf("InstallPack on a closed node: %v, want ErrClosed", err)
	}
}
