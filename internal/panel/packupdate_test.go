package panel

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// indexOf is a modpack's index for Minecraft game and a build of Fabric, with
// mods, versions on the test's Modrinth.
func indexOf(game, build string, mods ...siteVersion) string {
	var files []string
	for _, m := range mods {
		files = append(files, fmt.Sprintf(`{"path": "mods/%s", "hashes": {"sha512": %q}, "downloads": [%q], "fileSize": 7}`, m.fileName(), sum512(m.id), m.url()))
	}
	return fmt.Sprintf(`{"formatVersion": 1, "game": "minecraft", "dependencies": {"minecraft": %q, "fabric-loader": %q}, "files": [%s]}`,
		game, build, strings.Join(files, ","))
}

// modOf is version day of a project whose ID is letter, eight times.
func modOf(letter string, day int) siteVersion {
	return siteVersion{id: fmt.Sprintf("%sversio%d", letter, day), project: strings.Repeat(letter, 8), day: day}
}

const (
	oldPackID modrinth.ID = "oldpack1"
	newPackID modrinth.ID = "newpack1"
)

// ofPack is a fixture whose server 1 is made of a modpack and has files. The
// pack's next version is for Minecraft 26.4: it updates a, b, c and d, drops
// e and adds f.
func ofPack(t *testing.T, files map[string]string) (*fixture, *site) {
	t.Helper()
	f, s := withContent(t, files,
		siteVersion{id: "olderpac", project: "pppppppp", day: 1, pack: indexOf("26.3", "0.19", modOf("a", 1))},
		siteVersion{id: string(oldPackID), project: "pppppppp", day: 2, pack: indexOf("26.3", "0.20", modOf("a", 1), modOf("b", 1), modOf("c", 1), modOf("d", 1), modOf("e", 1), modOf("k", 1))},
		siteVersion{id: string(newPackID), project: "pppppppp", day: 3, games: "26.4", pack: indexOf("26.4", "0.21", modOf("a", 2), modOf("b", 2), modOf("c", 2), modOf("d", 2), modOf("f", 1), modOf("k", 1))},
		siteVersion{id: "betapack", project: "pppppppp", day: 4, channel: "beta", games: "26.4", pack: indexOf("26.4", "0.21", modOf("a", 2))},
		siteVersion{id: "backpack", project: "pppppppp", day: 5, games: "26.2", pack: indexOf("26.2", "0.21", modOf("a", 2))},
		siteVersion{id: "forgepac", project: "pppppppp", day: 6, loader: "forge", pack: indexOf("26.4", "0.21")},
		siteVersion{id: "liarpack", project: "pppppppp", day: 7, pack: indexOf("26.2", "0.21")}, // it says 26.3 on Modrinth
		siteVersion{id: "otherpac", project: "qqqqqqqq", day: 9, pack: indexOf("26.3", "0.20")},
		modOf("a", 1), modOf("a", 2), modOf("b", 1), modOf("b", 2), modOf("b", 9), modOf("c", 1), modOf("c", 2), modOf("d", 1), modOf("d", 2),
		modOf("e", 1), modOf("f", 1), modOf("k", 1), modOf("k", 2),
		siteVersion{id: "gversio1", project: "gggggggg", day: 1}, siteVersion{id: "gversio2", project: "gggggggg", day: 2, games: "26.4"},
		siteVersion{id: "hversio1", project: "hhhhhhhh", day: 1}, siteVersion{id: "hversio2", project: "hhhhhhhh", day: 2},
	)
	f.setPack(t, oldPackID, "")
	return f, s
}

func (f *fixture) setPack(t *testing.T, pack, next modrinth.ID) {
	t.Helper()
	if _, err := f.db.ExecContext(t.Context(), `UPDATE servers SET pack = ?, next_pack = ?, game_version = '26.3', build = '0.20' WHERE id = 1`, pack, next); err != nil {
		t.Fatal(err)
	}
}

// packOf is what the panel has stored of server 1's pack and software.
func (f *fixture) packOf(t *testing.T) string {
	t.Helper()
	return f.query(t, `SELECT pack || ' ' || next_pack || ' ' || game_version || ' ' || build || ' ' || jar FROM servers WHERE id = 1`)
}

// someFiles are the server's own, of which it has changed every kind: b is
// newer, c is off, d is gone, and g and h are its owner's.
func someFiles() map[string]string {
	return map[string]string{
		"mods/aaaaaaaa-1.jar": "aversio1", "mods/bbbbbbbb-9.jar": "bversio9", "mods/cccccccc-1.jar.disabled": "cversio1", "mods/eeeeeeee-1.jar": "eversio1",
		"mods/kkkkkkkk-1.jar": "kversio1", "mods/gggggggg-1.jar": "gversio1", "mods/hhhhhhhh-1.jar": "hversio1", "mods/own.jar": "own",
	}
}

func ids(list []modrinth.Version) string {
	var all []string
	for _, v := range list {
		all = append(all, string(v.ID))
	}
	return strings.Join(all, " ")
}

func TestModpackOf(t *testing.T) {
	tests := []struct {
		name    string
		marker  string // "" for none
		next    modrinth.ID
		want    string // the version, whether it is unfinished, and the newer ones
		wantRow string // pack and next_pack afterwards
	}{
		{name: "as it was made", want: "oldpack1 false: liarpack betapack newpack1", wantRow: "oldpack1 "},
		{name: "a restored backup", marker: "olderpac", want: "olderpac false: liarpack betapack newpack1 oldpack1", wantRow: "oldpack1 "},
		{name: "a file of another pack", marker: "otherpac", want: "oldpack1 false: liarpack betapack newpack1", wantRow: "oldpack1 "},
		{name: "a file of nothing", marker: "../../x\n", want: "oldpack1 false: liarpack betapack newpack1", wantRow: "oldpack1 "},
		{name: "an update that changed nothing", next: newPackID, want: "oldpack1 false: liarpack betapack newpack1", wantRow: "oldpack1 "},
		{name: "an update that was cut short among the files", marker: "olderpac newpack1", next: newPackID, want: "olderpac true: newpack1", wantRow: "oldpack1 newpack1"},
		{name: "the first update, cut short among the files", marker: " newpack1", next: newPackID, want: "oldpack1 true: newpack1", wantRow: "oldpack1 newpack1"},
		{name: "a restored backup from amid an update", marker: "olderpac newpack1", want: "olderpac false: liarpack betapack newpack1 oldpack1", wantRow: "oldpack1 "},
		{name: "an update that has to be finished", marker: "newpack1", next: newPackID, want: "newpack1 true: newpack1", wantRow: "oldpack1 newpack1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := someFiles()
			if tt.marker != "" {
				files[nodeapi.ModpackFile] = tt.marker
			}
			f, _ := ofPack(t, files)
			f.setPack(t, oldPackID, tt.next)
			p, err := f.svc.ModpackOf(t.Context(), accessActors["owner"], 1)
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprintf("%s %t: %s", p.Version.ID, p.Unfinished, ids(p.Newer)); got != tt.want || p.Project.Title != "PPPPPPPP" {
				t.Errorf("ModpackOf = %q of %s, want %q", got, p.Project.Title, tt.want)
			}
			if got := f.query(t, `SELECT pack || ' ' || next_pack FROM servers WHERE id = 1`); got != tt.wantRow {
				t.Errorf("stored %q, want %q", got, tt.wantRow)
			}
		})
	}
}

func modLines(list []PackMod) string {
	var lines []string
	for _, m := range list {
		lines = append(lines, fmt.Sprintf("%s %s>%s", m.Project.Title, m.From.ID, m.To.ID))
	}
	return strings.Join(lines, ", ")
}

func TestOfferPackUpdate(t *testing.T) {
	f, _ := ofPack(t, someFiles())
	o, err := f.svc.OfferPackUpdate(t.Context(), accessActors["owner"], 1, newPackID)
	if err != nil {
		t.Fatal(err)
	}
	if want := (loaders.Pinned{Loader: loaders.Fabric, Game: "26.4", Build: "0.21"}); o.Software != want || o.Version.ID != newPackID {
		t.Errorf("offer = %v of %s, want %v", o.Software, o.Version.ID, want)
	}
	if got, want := modLines(o.Mods), "AAAAAAAA aversio1>aversio2, BBBBBBBB bversio9>bversio2, CCCCCCCC cversio1>cversio2, FFFFFFFF >fversio1, EEEEEEEE eversio1>"; got != want {
		t.Errorf("mods = %s\nwant %s", got, want)
	}
	if !slices.Equal(o.Misfits, []string{"HHHHHHHH"}) {
		t.Errorf("misfits = %q, want only the owner's mod with nothing for 26.4", o.Misfits)
	}
	if len(f.node.packs) != 0 || scalar(t, f.db, auditRows) != "" || f.packOf(t) != "oldpack1  26.3 0.20 fabric-server-26.3-7.jar" {
		t.Errorf("looking changed something: %s", f.packOf(t))
	}
}

// updateLines is what the node was asked to do: the files that it puts, then
// what goes.
func updateLines(t *testing.T, u nodeapi.PackUpdate) string {
	t.Helper()
	var lines []string
	for _, i := range u.To.Files() {
		p, err := i.Path()
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, p.Name())
	}
	for _, g := range u.Gone {
		lines = append(lines, fmt.Sprintf("-%s %t", g.Path.Name(), g.Aside))
	}
	return strings.Join(lines, " ")
}

func TestUpdatePackPlan(t *testing.T) {
	const all = "aaaaaaaa-2.jar bbbbbbbb-2.jar cccccccc-2.jar dddddddd-2.jar ffffffff-1.jar kkkkkkkk-1.jar"
	whole := func(change func(files map[string]string)) map[string]string {
		files := map[string]string{}
		for _, m := range []string{"a", "b", "c", "d", "e", "k"} {
			files["mods/"+strings.Repeat(m, 8)+"-1.jar"] = m + "versio1"
		}
		change(files)
		return files
	}
	tests := []struct {
		name   string
		change func(files map[string]string)
		want   string
	}{
		{name: "untouched", change: func(map[string]string) {}, want: all},
		{name: "removed by the owner", change: func(f map[string]string) { delete(f, "mods/dddddddd-1.jar") }, want: strings.Replace(all, " dddddddd-2.jar", "", 1)},
		{name: "one the pack did not change, removed", change: func(f map[string]string) { delete(f, "mods/kkkkkkkk-1.jar") }, want: all}, // the node leaves it
		{name: "off", change: func(f map[string]string) {
			delete(f, "mods/cccccccc-1.jar")
			f["mods/cccccccc-1.jar.disabled"] = "cversio1"
		},
			want: strings.Replace(all, "cccccccc-2.jar", "cccccccc-2.jar.disabled", 1)},
		{name: "updated by the owner", change: func(f map[string]string) { delete(f, "mods/bbbbbbbb-1.jar"); f["mods/bbbbbbbb-9.jar"] = "bversio9" },
			want: all + " -bbbbbbbb-9.jar false"},
		{name: "the owner's own, now the pack's too", change: func(f map[string]string) { f["mods/mine.jar.disabled"] = "fversio1" },
			want: strings.Replace(all, "ffffffff-1.jar", "ffffffff-1.jar.disabled", 1) + " -mine.jar.disabled false"},
		{name: "changed by hand", change: func(f map[string]string) { f["mods/aaaaaaaa-1.jar"] = "patched" }, want: all + " -aaaaaaaa-1.jar true"},
		{name: "changed by hand, and off", change: func(f map[string]string) {
			delete(f, "mods/aaaaaaaa-1.jar")
			f["mods/aaaaaaaa-1.jar.disabled"] = "patched"
		},
			want: strings.Replace(all, "aaaaaaaa-2.jar", "aaaaaaaa-2.jar.disabled", 1) + " -aaaaaaaa-1.jar.disabled true"},
		{name: "half updated already", change: func(f map[string]string) {
			f["mods/aaaaaaaa-2.jar"] = "aversio2"
			delete(f, "mods/bbbbbbbb-1.jar")
			f["mods/bbbbbbbb-2.jar"] = "bversio2"
		}, want: all},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := ofPack(t, whole(tt.change))
			f.node.holds = true
			if err := f.svc.UpdatePack(t.Context(), accessActors["owner"], 1, newPackID, true); err != nil {
				t.Fatal(err)
			}
			if len(f.node.packs) != 1 {
				t.Fatalf("the node was asked %q, want one update", f.node.tasks)
			}
			u := f.node.packs[0]
			if got := updateLines(t, u); got != tt.want {
				t.Errorf("update =\n%s\nwant\n%s", got, tt.want)
			}
			if !u.Backup || u.Version != string(newPackID) || !strings.Contains(u.From.URL(), "/oldpack1/") || !strings.Contains(u.To.URL(), "/newpack1/") || len(u.From.Files()) != 6 {
				t.Errorf("update = %+v", u)
			}
		})
	}
}

// free ends the update of server id's modpack that f.holds, with marker in the
// server's folder.
func (f *fakeNode) free(id int64, marker string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.holds, f.held = false, 0
	f.backups = map[int64]nodeapi.Backups{id: {Last: nodeapi.LastTask{Task: nodeapi.TaskPack}}}
	if f.files == nil {
		f.files = map[string]string{}
	}
	if marker != "" {
		f.files[nodeapi.ModpackFile] = marker
	}
}

const (
	asItWas = "oldpack1  26.3 0.20 fabric-server-26.3-7.jar"
	updated = "oldpack1  26.4 0.21 fabric-server-26.4-0.21.jar"
)

// waitPack waits until the panel has stored want of server 1's pack.
func (f *fixture) waitPack(t *testing.T, want string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); f.packOf(t) != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("stored %q, want %q", f.packOf(t), want)
		}
	}
}

// TestUpdatePackUntilItsEnd: the server doesn't start or change meanwhile, and
// has the new software only if the new files are there.
func TestUpdatePackUntilItsEnd(t *testing.T) {
	for _, tt := range []struct{ name, marker, want string }{
		{name: "it works", marker: string(newPackID), want: updated},
		{name: "it fails", want: asItWas},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := ofPack(t, someFiles())
			f.svc.packPoll = time.Millisecond
			ctx, owner := t.Context(), accessActors["owner"]
			f.node.holds = true
			if err := f.svc.UpdatePack(ctx, owner, 1, newPackID, false); err != nil {
				t.Fatal(err)
			}
			if got := f.packOf(t); got != "oldpack1 newpack1 26.3 0.20 fabric-server-26.3-7.jar" {
				t.Errorf("meanwhile stored %q, want the old software and what comes", got)
			}
			game := "26.4"
			for what, call := range map[string]func() error{
				"Start":        func() error { return f.svc.Start(ctx, owner, 1) },
				"an upgrade":   func() error { return f.svc.Edit(ctx, owner, 1, Edit{Game: &game}) },
				"RetryInstall": func() error { return f.svc.RetryInstall(ctx, owner, 1) },
				"another":      func() error { return f.svc.UpdatePack(ctx, owner, 1, newPackID, false) },
			} {
				if err := call(); !errors.Is(err, nodeapi.ErrBusy) {
					t.Errorf("%s meanwhile: %v, want ErrBusy", what, err)
				}
			}
			f.node.free(1, tt.marker)
			f.waitPack(t, tt.want)
			if err := f.svc.Start(ctx, owner, 1); err != nil {
				t.Errorf("Start afterwards: %v", err)
			}
			if got := scalar(t, f.db, auditRows); !strings.Contains(got, "2|pack_update|oldpack1 to newpack1, fabric 26.4 0.21") {
				t.Errorf("audit rows = %q, want the update", got)
			}
		})
	}
}

// TestModpackOfRestoredBackup: a backup from before the first update names no
// version, as a new server's files don't. They are the ones it was made of.
func TestModpackOfRestoredBackup(t *testing.T) {
	f, _ := ofPack(t, someFiles())
	f.svc.packPoll = time.Millisecond
	f.node.holds = true
	if err := f.svc.UpdatePack(t.Context(), CLI, 1, newPackID, true); err != nil {
		t.Fatal(err)
	}
	f.node.free(1, string(newPackID))
	f.waitPack(t, updated)
	for _, tt := range []struct{ marker, want string }{{marker: string(newPackID), want: "newpack1: betapack"}, {want: "oldpack1: betapack newpack1"}} {
		f.node.mu.Lock()
		delete(f.node.files, nodeapi.ModpackFile)
		if tt.marker != "" {
			f.node.files[nodeapi.ModpackFile] = tt.marker
		}
		f.node.mu.Unlock()
		p, err := f.svc.ModpackOf(t.Context(), CLI, 1)
		if got := string(p.Version.ID) + ": " + ids(p.Newer); err != nil || got != tt.want {
			t.Errorf("with %q in the world: %q, %v; want %q", tt.marker, got, err, tt.want)
		}
	}
}

// TestUpdatePackBeforeItIsStored: the node is done, and the panel has yet to
// ask. That is no update that was cut short.
func TestUpdatePackBeforeItIsStored(t *testing.T) {
	f, _ := ofPack(t, someFiles())
	f.svc.packPoll = time.Hour
	if err := f.svc.UpdatePack(t.Context(), CLI, 1, newPackID, false); err != nil {
		t.Fatal(err)
	}
	f.node.free(1, string(newPackID))
	if _, err := f.svc.ModpackOf(t.Context(), CLI, 1); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("ModpackOf: %v, want ErrBusy", err)
	}
	if err := f.svc.Start(t.Context(), CLI, 1); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("Start: %v, want ErrBusy", err)
	}
}

// TestUpdatePackCutShort is a cblstk that stopped after the files changed and
// before it knew: nothing starts until the update is done again.
func TestUpdatePackCutShort(t *testing.T) {
	for name, marker := range map[string]string{"after the files": string(newPackID), "among the files": " " + string(newPackID)} {
		t.Run(name, func(t *testing.T) { testCutShort(t, marker) })
	}
}

func testCutShort(t *testing.T, marker string) {
	files := someFiles()
	files[nodeapi.ModpackFile] = marker
	f, _ := ofPack(t, files)
	f.svc.packPoll = time.Millisecond
	f.setPack(t, oldPackID, newPackID)
	ctx := t.Context()
	game := "26.4"
	for what, call := range map[string]func() error{
		"Start":           func() error { return f.svc.Start(ctx, CLI, 1) },
		"an upgrade":      func() error { return f.svc.Edit(ctx, CLI, 1, Edit{Game: &game}) },
		"RetryInstall":    func() error { return f.svc.RetryInstall(ctx, CLI, 1) },
		"another version": func() error { return f.svc.UpdatePack(ctx, CLI, 1, "betapack", false) },
	} {
		if err := call(); !errors.Is(err, ErrPackUnfinished) {
			t.Errorf("%s: %v, want ErrPackUnfinished", what, err)
		}
	}
	f.node.holds = true
	if err := f.svc.UpdatePack(ctx, CLI, 1, newPackID, false); err != nil {
		t.Fatalf("the same again: %v", err)
	}
	f.node.free(1, string(newPackID))
	f.waitPack(t, updated)

	// A backup from before it, restored instead: that is a whole server.
	f.setPack(t, oldPackID, newPackID)
	f.node.free(1, "olderpac")
	if err := f.svc.Start(ctx, CLI, 1); err != nil {
		t.Errorf("Start with a backup restored: %v", err)
	}
}

func TestUpdatePackRefuses(t *testing.T) {
	tests := []struct {
		name    string
		version modrinth.ID
		give    func(*fixture, *site)
		want    error
	}{
		{name: "an older Minecraft", version: "backpack", want: modrinth.ErrNotFound},
		{name: "an older Minecraft that Modrinth doesn't tell of", version: "liarpack", want: ErrNotNewer},
		{name: "another loader", version: "forgepac", want: modrinth.ErrNotFound},
		{name: "another pack", version: "otherpac", want: modrinth.ErrNotFound},
		{name: "the version it has", version: oldPackID, want: modrinth.ErrNotFound},
		{name: "an older version", version: "olderpac", want: modrinth.ErrNotFound},
		{name: "a server that sleeps", give: func(f *fixture, _ *site) {
			f.node.live = []nodeapi.Status{{ServerID: 1, State: nodeapi.StateSleeping}}
		}, want: ErrNotStopped},
		{name: "a server that never ran", give: func(f *fixture, _ *site) { f.exec(t, `UPDATE servers SET pending_pack = pack`) }, want: ErrPackPending},
		{name: "a server of no pack", give: func(f *fixture, _ *site) { f.exec(t, `UPDATE servers SET pack = ''`) }, want: ErrNoPack},
		{name: "a jar of its own", give: func(f *fixture, _ *site) { f.exec(t, `UPDATE servers SET loader = '', pack = ''`) }, want: ErrNoPack},
		{name: "the version it has is gone from Modrinth", give: func(_ *fixture, s *site) {
			s.releases = slices.DeleteFunc(s.releases, func(v siteVersion) bool { return v.id == string(oldPackID) })
		}, want: ErrPackGone},
		{name: "Modrinth down", give: func(_ *fixture, s *site) { s.down = true }, want: ErrModrinth},
		{name: "a node that refuses", give: func(f *fixture, _ *site) { f.node.packErr = nodeapi.ErrRunning }, want: nodeapi.ErrRunning},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, s := ofPack(t, someFiles())
			if tt.give != nil {
				tt.give(f, s)
			}
			if tt.version == "" {
				tt.version = newPackID
			}
			if err := f.svc.UpdatePack(t.Context(), accessActors["owner"], 1, tt.version, true); !errors.Is(err, tt.want) {
				t.Errorf("UpdatePack: %v, want %v", err, tt.want)
			}
			if _, ok := Refusal(tt.want); !ok {
				t.Errorf("%v is not told to whoever asked", tt.want)
			}
			if len(f.node.packs) != 0 || f.query(t, `SELECT next_pack FROM servers WHERE id = 1`) != "" {
				t.Error("something is being updated")
			}
		})
	}
}

func (f *fixture) exec(t *testing.T, q string) {
	t.Helper()
	if _, err := f.db.ExecContext(t.Context(), q+` WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
}

func TestPackUpdatesAreForOwners(t *testing.T) {
	f, _ := ofPack(t, someFiles())
	for name, call := range map[string]func(Actor) error{
		"ModpackOf":       func(by Actor) error { _, err := f.svc.ModpackOf(t.Context(), by, 1); return err },
		"OfferPackUpdate": func(by Actor) error { _, err := f.svc.OfferPackUpdate(t.Context(), by, 1, newPackID); return err },
		"UpdatePack":      func(by Actor) error { return f.svc.UpdatePack(t.Context(), by, 1, newPackID, false) },
	} {
		for role, want := range map[string]error{"viewer": ErrForbidden, "operator": ErrForbidden, "stranger": ErrNotFound} {
			if err := call(accessActors[role]); !errors.Is(err, want) {
				t.Errorf("%s by a %s: %v, want %v", name, role, err, want)
			}
		}
		if len(f.node.tasks) != 0 {
			t.Fatalf("%s reached the node for someone who may not: %q", name, f.node.tasks)
		}
	}
}

// The pack's own mods are tested together: only its next version changes
// them.
func TestUpdateEverythingLeavesThePacksMods(t *testing.T) {
	f, s := ofPack(t, someFiles())
	got, err := f.svc.Updates(t.Context(), accessActors["owner"], 1)
	if want := []string{"mod HHHHHHHH hhhhhhhh-1.jar: hversio1 to hversio2"}; err != nil || !slices.Equal(changeLines(got), want) {
		t.Errorf("Updates = %q, %v; want %q", changeLines(got), err, want)
	}
	s.releases = slices.DeleteFunc(s.releases, func(v siteVersion) bool { return v.id == string(oldPackID) })
	if err := f.svc.UpdateEverything(t.Context(), CLI, 1); !errors.Is(err, ErrPackGone) || len(f.node.installs) != 0 {
		t.Errorf("without knowing which are the pack's: %v, want ErrPackGone", err)
	}
}
