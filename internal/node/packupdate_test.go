package node

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

const (
	oldPack  = "old.mrpack"
	newPack  = "new.mrpack"
	oldJar   = "fabric-server-1-1.jar"
	newJar   = "fabric-server-1-2.jar"
	newJarAt = "/v2/versions/loader/1/2/1/server/jar"
)

// updateFixture is an installFixture whose server is made of a modpack that
// has a newer version.
type updateFixture struct {
	*installFixture
	bodies map[string]string // what there is to download, by file name
	was    string            // what a test took out of bodies
	asked  []string
	jar    nodeapi.Download
	update nodeapi.PackUpdate
}

// newUpdateFixture is of a server that has files, whose pack has the old
// overrides and mods, and then the new ones: each name, content and so on.
func newUpdateFixture(t *testing.T, cfg config, files map[string]string, oldOver, oldMods, newOver, newMods []string) *updateFixture {
	t.Helper()
	f := &updateFixture{bodies: map[string]string{"jar": "the new jar"}}
	f.installFixture = newInstallFixture(t, cfg, func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		f.asked = append(f.asked, name)
		body, ok := f.bodies[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		serve(body)(w, r)
	})
	f.r.real = &runner.Process{Root: filepath.Dir(f.srv.Dir)}
	f.r.setWorld("a backup", nil)
	f.srv.Jar = oldJar
	f.put(t, map[string]string{oldJar: "the old jar", "eula.txt": "eula=true\n"})
	f.put(t, files)
	f.jar = download(t, "https://meta.fabricmc.net"+newJarAt, newJar, "")
	f.update = nodeapi.PackUpdate{Version: "newversi", From: f.version(t, oldPack, oldOver, oldMods), To: f.version(t, newPack, newOver, newMods)}
	return f
}

func (f *updateFixture) put(t *testing.T, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(f.srv.Dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
}

// version is a version of the pack whose archive is called name.
func (f *updateFixture) version(t *testing.T, name string, overrides, mods []string) nodeapi.Modpack {
	t.Helper()
	archive := zipOf(t, overrides...)
	f.bodies[name] = archive
	var files []nodeapi.FileInstall
	for i := 0; i < len(mods); i += 2 {
		file, off := strings.CutSuffix(mods[i], " off")
		f.bodies[file] = mods[i+1]
		install := add(t, "mods", file, mods[i+1], "")
		install.Off = off
		files = append(files, install)
	}
	p, err := nodeapi.ParseModpack(contentURL+name, sumOf(archive), files)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// run does the update to its end and returns how it went.
func (f *updateFixture) run(t *testing.T) nodeapi.LastTask {
	t.Helper()
	f.asked = nil
	if err := f.UpdatePack(t.Context(), f.srv, f.jar, f.update); err != nil {
		t.Fatalf("UpdatePack: %v", err)
	}
	last := waitTask(t, f.Local, f.srv.ID).Last
	if last.Task != nodeapi.TaskPack || last.At.IsZero() {
		t.Errorf("last task = %+v, want the update", last)
	}
	return last
}

// wantFiles checks the server's files, but for its two jars and the EULA.
func (f *updateFixture) wantFiles(t *testing.T, want map[string]string) {
	t.Helper()
	got := f.tree(t)
	for _, name := range []string{oldJar, newJar, "eula.txt"} {
		delete(got, name)
	}
	if !maps.Equal(got, want) {
		t.Errorf("the server's files = %q, want %q", got, want)
	}
}

func TestUpdatePack(t *testing.T) {
	f := newUpdateFixture(t, config{}, map[string]string{
		"config/same": "changed", "config/new": "old", "config/mine": "mine", "config/gone": "old", "config/kept": "mine", "own": "own",
		"mods/a-1.jar": "a 1", "mods/b-1.jar.disabled": "b 1", "mods/c.jar.disabled": "c 1", "mods/d-15.jar": "d 15", "mods/e-1.jar": "patched",
	},
		[]string{"overrides/config/same", "same", "overrides/config/new", "lost", "server-overrides/config/new", "old", "overrides/config/mine", "old",
			"overrides/config/gone", "old", "overrides/config/kept", "old", "overrides/config/removed", "old"},
		[]string{"a-1.jar", "a 1", "b-1.jar", "b 1", "c.jar", "c 1", "d-1.jar", "d 1", "e-1.jar", "e 1"},
		[]string{"overrides/config/same", "same", "overrides/config/new", "lost", "server-overrides/config/new", "new", "overrides/config/mine", "new",
			"overrides/config/removed", "new", "overrides/config/added", "added"},
		[]string{"a-2.jar", "a 2", "b-2.jar off", "b 2", "c.jar off", "c 2", "d-2.jar", "d 2", "e-2.jar", "e 2"})
	f.update.Gone = []nodeapi.PackFile{
		{Path: filePath(t, "mods/d-15.jar"), SHA512: sumOf("d 15")},
		{Path: filePath(t, "mods/e-1.jar"), SHA512: sumOf("patched"), Aside: true},
	}
	want := map[string]string{
		"config/same": "changed", "config/new": "new", "config/mine": "new", "config/mine.old": "mine", "config/kept": "mine", "config/added": "added", "own": "own",
		"mods/a-2.jar": "a 2", "mods/b-2.jar.disabled": "b 2", "mods/c.jar.disabled": "c 2", "mods/d-2.jar": "d 2", "mods/e-2.jar": "e 2", "mods/e-1.jar.old": "patched",
		world.ModpackMarker: "newversi",
	}
	for _, when := range []string{"once", "again"} { // as after a crash before the panel knew
		if last := f.run(t); last.Failed {
			t.Fatalf("%s: the update failed: %s", when, f.logged)
		}
		f.wantFiles(t, want)
		wantFile(t, filepath.Join(f.srv.Dir, oldJar), "the old jar")
		wantFile(t, filepath.Join(f.srv.Dir, newJar), "the new jar")
	}
	if slices.Contains(f.asked, "jar") {
		t.Errorf("downloaded %q: the jar was there", f.asked)
	}
	if left, _ := filepath.Glob(filepath.Join(f.cfg.backups, "*")); len(left) != 0 {
		t.Errorf("the update left %q", left)
	}
}

// TestUpdatePackSwitchedOff: packs have files that are off themselves, and
// their owners switch mods on and off.
func TestUpdatePackSwitchedOff(t *testing.T) {
	const on, off = "mods/x.jar", "mods/x.jar.disabled"
	tests := []struct {
		name                string
		have, old, to, want map[string]string
	}{
		{name: "a config and an example of it", have: map[string]string{"c.json": "1", "c.json.disabled": "e1"},
			old: map[string]string{"c.json": "1", "c.json.disabled": "e1"}, to: map[string]string{"c.json": "2", "c.json.disabled": "e2"},
			want: map[string]string{"c.json": "2", "c.json.disabled": "e2"}},
		{name: "the example goes", have: map[string]string{"c.json": "1", "c.json.disabled": "e1"},
			old: map[string]string{"c.json": "1", "c.json.disabled": "e1"}, to: map[string]string{"c.json": "2"}, want: map[string]string{"c.json": "2"}},
		{name: "off by its owner", have: map[string]string{off: "1"}, old: map[string]string{on: "1"}, to: map[string]string{on: "2"}, want: map[string]string{off: "2"}},
		{name: "off by its owner, and it goes", have: map[string]string{off: "1"}, old: map[string]string{on: "1"}},
		{name: "off in the pack", have: map[string]string{off: "1"}, old: map[string]string{off: "1"}, to: map[string]string{off: "2"}, want: map[string]string{off: "2"}},
		{name: "off in the pack, on by its owner", have: map[string]string{on: "1"}, old: map[string]string{off: "1"}, to: map[string]string{off: "2"}, want: map[string]string{on: "2"}},
		{name: "off in the pack, removed by its owner", old: map[string]string{off: "1"}, to: map[string]string{off: "2"}},
		{name: "on in the new version", have: map[string]string{off: "1"}, old: map[string]string{off: "1"}, to: map[string]string{on: "2"}, want: map[string]string{on: "2"}},
		{name: "on in the new version, on by its owner before", have: map[string]string{on: "1"}, old: map[string]string{off: "1"}, to: map[string]string{on: "2"}, want: map[string]string{on: "2"}},
		{name: "off in the new version, and no more", have: map[string]string{on: "1"}, old: map[string]string{on: "1"}, to: map[string]string{off: "1"}, want: map[string]string{off: "1"}},
		{name: "two copies, one off", have: map[string]string{on: "1", off: "o1"}, old: map[string]string{on: "1", off: "o1"}, to: map[string]string{on: "2", off: "o2"}, want: map[string]string{on: "2", off: "o2"}},
	}
	overrides := func(files map[string]string) []string {
		list := []string{"overrides/always", "there"}
		for _, name := range slices.Sorted(maps.Keys(files)) {
			list = append(list, "overrides/"+name, files[name])
		}
		return list
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newUpdateFixture(t, config{}, tt.have, overrides(tt.old), nil, overrides(tt.to), nil)
			want := map[string]string{world.ModpackMarker: "newversi"}
			maps.Copy(want, tt.want)
			for _, when := range []string{"once", "again"} {
				if last := f.run(t); last.Failed {
					t.Fatalf("%s: the update failed: %s", when, f.logged)
				}
				f.wantFiles(t, want)
			}
		})
	}
}

// TestUpdatePackKeepsTheJars: a pack that has a jar's name, switched off, in
// both versions doesn't get at the jar by it.
func TestUpdatePackKeepsTheJars(t *testing.T) {
	for _, jar := range []string{oldJar, newJar} {
		over := "overrides/" + jar + ".disabled"
		f := newUpdateFixture(t, config{}, nil, []string{over, "1"}, nil, []string{over, "2"}, nil)
		if last := f.run(t); !last.Failed {
			t.Errorf("%s: the update works, want it refused", jar)
		}
		wantFile(t, filepath.Join(f.srv.Dir, oldJar), "the old jar")
		if got, err := os.ReadFile(filepath.Join(f.srv.Dir, newJar)); err == nil && string(got) != "the new jar" {
			t.Errorf("%s: the new jar is %q", jar, got)
		}
		if _, err := os.Stat(filepath.Join(f.srv.Dir, world.ModpackMarker)); err == nil {
			t.Errorf("%s: the world was changed", jar)
		}
	}
}

// simpleUpdate is of one config and one mod.
func simpleUpdate(t *testing.T, cfg config, newOver ...string) *updateFixture {
	t.Helper()
	return newUpdateFixture(t, cfg, map[string]string{"config/a": "old", "mods/a-1.jar": "a 1"},
		[]string{"overrides/config/a", "old"}, []string{"a-1.jar", "a 1"}, slices.Concat([]string{"overrides/config/a", "new"}, newOver), []string{"a-2.jar", "a 2"})
}

func TestUpdatePackBacksUpFirst(t *testing.T) {
	f := simpleUpdate(t, config{})
	f.update.Backup = true
	last := f.run(t)
	if last.Failed || last.Backup == (nodeapi.BackupName{}) {
		t.Fatalf("last task = %+v: %s", last, f.logged)
	}
	list := backups(t, f.Local, f.srv.ID).List
	if len(list) != 1 || list[0].Name != last.Backup || last.Backup.Kind() != nodeapi.BackupManual {
		t.Errorf("backups = %+v, want the one of %+v", list, last)
	}
}

// TestUpdatePackFails: whatever goes wrong before the files change, the
// server has what it had, and doing it again once it is mended works.
func TestUpdatePackFails(t *testing.T) {
	tests := []struct {
		name    string
		cfg     config
		newOver []string
		break_  func(*updateFixture)
		mend    func(*updateFixture) // nil: it can't be
	}{
		{name: "the backup", break_: func(f *updateFixture) { f.update.Backup = true; f.r.setWorld("", errors.New("no world")) },
			mend: func(f *updateFixture) { f.r.setWorld("a backup", nil) }},
		{name: "the old version is gone", break_: func(f *updateFixture) { f.was, f.bodies[oldPack] = f.bodies[oldPack], "other" },
			mend: func(f *updateFixture) { f.bodies[oldPack] = f.was }},
		{name: "the new version is another", break_: func(f *updateFixture) { f.was, f.bodies[newPack] = f.bodies[newPack], "other" },
			mend: func(f *updateFixture) { f.bodies[newPack] = f.was }},
		{name: "a mod is another", break_: func(f *updateFixture) { f.bodies["a-2.jar"] = "malware" },
			mend: func(f *updateFixture) { f.bodies["a-2.jar"] = "a 2" }},
		{name: "the jar is gone", break_: func(f *updateFixture) { delete(f.bodies, "jar") },
			mend: func(f *updateFixture) { f.bodies["jar"] = "the new jar" }},
		{name: "a file outside the server", newOver: []string{"overrides/../../out", "out"}},
		{name: "a file in place of the jar", newOver: []string{"overrides/" + newJar, "x"}},
		{name: "a file in place of the old jar", newOver: []string{"overrides/" + oldJar, "x"}},
		{name: "a file in cblstk's name", newOver: []string{"overrides/" + world.ModpackMarker, "x"}},
		{name: "a file where the server has a folder", newOver: []string{"overrides/mods", "x"}},
		{name: "too big", cfg: config{packMax: 10}, newOver: []string{"overrides/b", "123456789"}},
		{name: "a full disk", cfg: config{minFree: 100, free: func(string) (uint64, error) { return 99, nil }}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := simpleUpdate(t, tt.cfg, tt.newOver...)
			if tt.break_ != nil {
				tt.break_(f)
			}
			if last := f.run(t); !last.Failed {
				t.Fatal("the update went well")
			}
			f.wantFiles(t, map[string]string{"config/a": "old", "mods/a-1.jar": "a 1"})
			wantFile(t, filepath.Join(f.srv.Dir, oldJar), "the old jar")
			if tt.mend == nil {
				return
			}
			tt.mend(f)
			if last := f.run(t); last.Failed {
				t.Fatalf("the update failed again: %s", f.logged)
			}
			f.wantFiles(t, map[string]string{"config/a": "new", "mods/a-2.jar": "a 2", world.ModpackMarker: "newversi"})
		})
	}
}

// TestUpdatePackAsBigAsAllowed: the limit is for all the files together.
func TestUpdatePackAsBigAsAllowed(t *testing.T) {
	f := simpleUpdate(t, config{packMax: 10}, "overrides/b", "1234")
	if last := f.run(t); last.Failed {
		t.Errorf("the update failed: %s", f.logged)
	}
}

func TestUpdatePackRefuses(t *testing.T) {
	t.Run("a running server", func(t *testing.T) {
		f := simpleUpdate(t, config{})
		if err := f.StartServer(t.Context(), f.srv); err != nil {
			t.Fatal(err)
		}
		wantEvent(t, f.events, 1, nodeapi.StateStopped, nodeapi.StateStarting)
		if err := f.UpdatePack(t.Context(), f.srv, f.jar, f.update); !errors.Is(err, nodeapi.ErrBusy) {
			t.Errorf("UpdatePack while it starts: %v, want ErrBusy", err)
		}
		f.r.last().emit(doneLine)
		wantEvent(t, f.events, 1, nodeapi.StateStarting, nodeapi.StateRunning)
		if err := f.UpdatePack(t.Context(), f.srv, f.jar, f.update); !errors.Is(err, nodeapi.ErrRunning) {
			t.Errorf("UpdatePack: %v, want ErrRunning", err)
		}
	})
	t.Run("a runner without files", func(t *testing.T) {
		n, err := Open(t.Context(), startOnly{}, Options{Servers: t.TempDir(), Backups: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		if err := n.UpdatePack(t.Context(), testServer(1), nodeapi.Download{}, nodeapi.PackUpdate{}); !errors.Is(err, errors.ErrUnsupported) {
			t.Errorf("UpdatePack: %v, want ErrUnsupported", err)
		}
	})
}

// TestShutdownEndsAnUpdate that waits for its download.
func TestShutdownEndsAnUpdate(t *testing.T) {
	f := simpleUpdate(t, config{})
	asked := make(chan struct{})
	inner := f.cfg.transport
	f.cfg.transport = roundTripper(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "a-2.jar") {
			close(asked)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return inner.RoundTrip(r)
	})
	if err := f.UpdatePack(t.Context(), f.srv, f.jar, f.update); err != nil {
		t.Fatal(err)
	}
	<-asked
	if err := f.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.wantFiles(t, map[string]string{"config/a": "old", "mods/a-1.jar": "a 1"})
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
