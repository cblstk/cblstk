package panel

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// packIndex is a modpack's index for Fabric 26.3 with one mod.
func packIndex(build string) string {
	return fmt.Sprintf(`{"formatVersion": 1, "game": "minecraft", "dependencies": {"minecraft": "26.3", "fabric-loader": %q},
		"files": [{"path": "mods/a.jar", "hashes": {"sha512": %q}, "downloads": ["https://cdn.modrinth.com/data/a/a.jar"], "fileSize": 7}]}`, build, sum512("a"))
}

const packID modrinth.ID = "pversio1"

// withPack is a fixture with a modpack on Modrinth.
func withPack(t *testing.T) (*fixture, *site) {
	t.Helper()
	return withContent(t, nil,
		siteVersion{id: string(packID), project: "pppppppp", day: 1, pack: packIndex("0.20.1")},
		siteVersion{id: "pversio2", project: "pppppppp", day: 2, pack: packIndex("none")},
		siteVersion{id: "pversio3", project: "pppppppp", day: 3, pack: `{"formatVersion": 9}`},
		siteVersion{id: "aversio1", project: "aaaaaaaa", day: 1},
	)
}

func packCreate() CreateServer {
	cs := validCreate()
	cs.Pack, cs.Loader, cs.Game = packID, loaders.Vanilla, "26.4" // the pack says better
	return cs
}

// pending is the modpack that server id waits for.
func (f *fixture) pending(t *testing.T, id int64) string {
	t.Helper()
	return f.query(t, fmt.Sprintf(`SELECT '[' || pending_pack || ']' FROM servers WHERE id = %d`, id))
}

const installsPack = "install 3 fabric-server-26.3-0.20.1.jar and 1 files of https://cdn.modrinth.com/data/pppppppp/versions/pversio1/pppppppp.mrpack"

func TestCreateOfPack(t *testing.T) {
	f, _ := withPack(t)
	srv, err := f.svc.Create(t.Context(), accessActors["admin"], packCreate())
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := loaders.Pinned{Loader: loaders.Fabric, Game: "26.3", Build: "0.20.1"}
	if srv.Software != want || srv.PendingPack != packID || srv.Jar != "fabric-server-26.3-0.20.1.jar" {
		t.Errorf("Create = %+v; want what the pack names, and the pack pending", srv)
	}
	if !slices.Equal(f.node.tasks, []string{installsPack}) {
		t.Errorf("node was asked %q, want %q", f.node.tasks, installsPack)
	}
	if got := f.query(t, `SELECT detail FROM audit_log WHERE action = 'server_create'`); got != "fabric 26.3 0.20.1, modpack pversio1" {
		t.Errorf("audit = %q", got)
	}
}

func TestCreateOfPackRefuses(t *testing.T) {
	tests := []struct {
		name string
		pack modrinth.ID
		by   string
		down bool
		want error
	}{
		{name: "not an admin", pack: packID, by: "owner", want: ErrForbidden},
		{name: "unknown", pack: "unknownx", by: "admin", want: modrinth.ErrNotFound},
		{name: "a build that is gone", pack: "pversio2", by: "admin", want: loaders.ErrNoBuild},
		{name: "a broken pack", pack: "pversio3", by: "admin", want: modrinth.ErrInvalidPack},
		{name: "a mod", pack: "aversio1", by: "admin", want: modrinth.ErrInvalidPack},
		{name: "Modrinth down", pack: packID, by: "admin", down: true, want: ErrModrinth},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, s := withPack(t)
			s.down = tt.down
			cs := packCreate()
			cs.Pack = tt.pack
			if _, err := f.svc.Create(t.Context(), accessActors[tt.by], cs); !errors.Is(err, tt.want) {
				t.Errorf("Create: %v, want %v", err, tt.want)
			}
			if n := f.query(t, `SELECT count(*) FROM servers`); n != "2" || len(f.node.tasks) != 0 {
				t.Errorf("%s servers, node was asked %q; want nothing made", n, f.node.tasks)
			}
		})
	}
}

// TestRetryPack: until its server has run, a retry installs the pack again,
// with the build it was to have.
func TestRetryPack(t *testing.T) {
	f, s := withPack(t)
	cs := packCreate()
	cs.Owner = "owner"
	f.node.taskErr = errors.New("disk on fire")
	srv, err := f.svc.Create(t.Context(), CLI, cs)
	if err == nil || srv.ID != 3 {
		t.Fatalf("Create = %+v, %v; want the server and why it is not installed", srv, err)
	}
	f.node.taskErr = nil
	// As if the installer that Fabric's jar comes with was another one now.
	if _, err := f.db.ExecContext(t.Context(), `UPDATE servers SET build = '0.20.1+1' WHERE id = 3`); err != nil {
		t.Fatal(err)
	}

	f.node.tasks = nil
	if err := f.svc.RetryInstall(t.Context(), accessActors["owner"], 3); err != nil {
		t.Fatalf("RetryInstall: %v", err)
	}
	if want := strings.Replace(installsPack, "0.20.1.jar", "0.20.1+1.jar", 1); !slices.Equal(f.node.tasks, []string{want}) {
		t.Errorf("node was asked %q, want %q", f.node.tasks, want)
	}
	game := "26.4"
	if err := f.svc.Edit(t.Context(), CLI, 3, Edit{Game: &game}); !errors.Is(err, ErrPackPending) {
		t.Errorf("an upgrade before it has run: %v, want ErrPackPending", err)
	}
	name := "renamed"
	if err := f.svc.Edit(t.Context(), CLI, 3, Edit{Name: &name}); err != nil {
		t.Errorf("a new name before it has run: %v", err)
	}
	s.down = true
	if err := f.svc.RetryInstall(t.Context(), CLI, 3); !errors.Is(err, ErrModrinth) {
		t.Errorf("with Modrinth down: %v, want ErrModrinth", err)
	}
	for _, st := range []nodeapi.State{nodeapi.StateStarting, nodeapi.StateCrashed} {
		f.node.emit(nodeapi.StateEvent{ServerID: 3, To: st})
		if got := f.pending(t, 3); got != "[pversio1]" {
			t.Errorf("%s: pending = %s, want the pack: the server never ran", st, got)
		}
	}
	for _, st := range []nodeapi.State{nodeapi.StateRunning, nodeapi.StateStopped} {
		f.node.emit(nodeapi.StateEvent{ServerID: 3, To: st})
		if got := f.pending(t, 3); got != "[]" {
			t.Errorf("%s: pending = %s, want none once it ran", st, got)
		}
	}

	f.node.tasks = nil // Modrinth is down, but has no part in it any more
	if err := f.svc.RetryInstall(t.Context(), CLI, 3); err != nil || !slices.Equal(f.node.tasks, []string{"install 3 fabric-server-26.3-7.jar"}) {
		t.Errorf("RetryInstall after it ran: %v, node was asked %q; want the current build alone", err, f.node.tasks)
	}
	if err := f.svc.Edit(t.Context(), CLI, 3, Edit{Game: &game}); err != nil {
		t.Errorf("an upgrade after it ran: %v", err)
	}
}

// TestPackOfLiveServer: a server found running when cblstk starts has its
// pack; one that is still starting may not.
func TestPackOfLiveServer(t *testing.T) {
	f := newFixtureOn(t, []nodeapi.Status{{ServerID: 1, State: nodeapi.StateRunning}, {ServerID: 2, State: nodeapi.StateStarting}},
		seedDemo, seedOther, `UPDATE servers SET pending_pack = 'pversio1'`)
	if one, two := f.pending(t, 1), f.pending(t, 2); one != "[]" || two != "[pversio1]" {
		t.Errorf("pending = %s and %s, want none and the pack", one, two)
	}
}

func TestOfferPack(t *testing.T) {
	f, s := withPack(t)
	got, err := f.svc.OfferPack(t.Context(), accessActors["admin"], packID)
	if err != nil || got.Project.Title != "PPPPPPPP" || got.Version.ID != packID || got.Software.String() != "fabric 26.3 0.20.1" {
		t.Errorf("OfferPack = %+v, %v", got, err)
	}
	if _, err := f.svc.OfferPack(t.Context(), CLI, "pversio3"); !errors.Is(err, modrinth.ErrInvalidPack) {
		t.Errorf("a broken pack: %v, want ErrInvalidPack", err)
	}
	s.down = true
	if _, err := f.svc.OfferPack(t.Context(), CLI, packID); !errors.Is(err, ErrModrinth) {
		t.Errorf("with Modrinth down: %v, want ErrModrinth", err)
	}
}

// TestFindPacks: the methods that find content find modpacks for a server
// that is yet to be made.
func TestFindPacks(t *testing.T) {
	f, s := withPack(t)
	ctx := t.Context()
	found, err := f.svc.FindContent(ctx, CLI, NoServer, modrinth.Modpack, ContentSearch{Words: "magic"})
	if err != nil || found.Total != 41 || !strings.Contains(s.searched[0], "project_type%3Amodpack") || strings.Contains(s.searched[0], "versions%3A") {
		t.Errorf("FindContent = %+v, %v, asked %q", found, err, s.searched)
	}
	o, err := f.svc.OfferContent(ctx, CLI, NoServer, modrinth.Modpack, "pppppppp", "")
	if err != nil || len(o.Versions) != 3 || o.Version.ID != "pversio3" || o.Project.Title != "PPPPPPPP" || o.Installed.ID != "" {
		t.Errorf("OfferContent = %+v, %v; want the newest of three", o, err)
	}
	if list, err := f.svc.ContentHistory(ctx, CLI, NoServer, modrinth.Modpack, "pppppppp"); err != nil || len(list) != 3 {
		t.Errorf("ContentHistory = %v, %v", list, err)
	}
	if about, err := f.svc.AboutContent(ctx, CLI, NoServer, modrinth.Modpack, projA); err != nil || !slices.Equal(about.Authors, []string{"ann"}) {
		t.Errorf("AboutContent = %+v, %v", about, err)
	}
	p, err := f.svc.ContentImage(ctx, CLI, NoServer, anImage(t, "/data/a.gif"))
	if err != nil {
		t.Fatalf("ContentImage: %v", err)
	}
	_ = p.Close()
}

// TestPacksAreForAdmins: whoever can't make a server learns nothing of
// packs, and a pack is for no server that is there, nor a mod for none.
func TestPacksAreForAdmins(t *testing.T) {
	f, s := withPack(t)
	ctx := t.Context()
	calls := map[string]func(Actor, int64, modrinth.Kind) error{
		"FindContent": func(by Actor, id int64, k modrinth.Kind) error {
			_, err := f.svc.FindContent(ctx, by, id, k, ContentSearch{})
			return err
		},
		"OfferContent": func(by Actor, id int64, k modrinth.Kind) error {
			_, err := f.svc.OfferContent(ctx, by, id, k, "pppppppp", "")
			return err
		},
		"AboutContent": func(by Actor, id int64, k modrinth.Kind) error {
			_, err := f.svc.AboutContent(ctx, by, id, k, projA)
			return err
		},
		"ContentHistory": func(by Actor, id int64, k modrinth.Kind) error {
			_, err := f.svc.ContentHistory(ctx, by, id, k, "pppppppp")
			return err
		},
	}
	for name, call := range calls {
		if err := call(CLI, 1, modrinth.Modpack); !errors.Is(err, modrinth.ErrUnknownKind) {
			t.Errorf("%s of a pack for a server: %v, want ErrUnknownKind", name, err)
		}
		if err := call(CLI, NoServer, modrinth.Mod); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s of a mod for no server: %v, want ErrNotFound", name, err)
		}
	}
	calls["ContentImage"] = func(by Actor, id int64, _ modrinth.Kind) error {
		_, err := f.svc.ContentImage(ctx, by, id, anImage(t, "/data/a.gif"))
		return err
	}
	calls["OfferPack"] = func(by Actor, _ int64, _ modrinth.Kind) error {
		_, err := f.svc.OfferPack(ctx, by, packID)
		return err
	}
	for name, call := range calls {
		for _, role := range []string{"owner", "operator", "viewer", "stranger"} {
			if err := call(accessActors[role], NoServer, modrinth.Modpack); !errors.Is(err, ErrForbidden) {
				t.Errorf("%s by a %s: %v, want ErrForbidden", name, role, err)
			}
		}
	}
	if len(s.searched) != 0 {
		t.Errorf("Modrinth was asked %q", s.searched)
	}
	// The methods that change content have nothing to change.
	for name, change := range map[string]func(context.Context, Actor, int64) error{
		"InstallContent": func(ctx context.Context, by Actor, id int64) error {
			return f.svc.InstallContent(ctx, by, id, modrinth.Modpack, "pppppppp", packID)
		},
		"UpdateContent": func(ctx context.Context, by Actor, id int64) error {
			return f.svc.UpdateContent(ctx, by, id, modrinth.Modpack, []string{"a"})
		},
	} {
		if err := change(ctx, CLI, NoServer); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s on no server: %v, want ErrNotFound", name, err)
		}
	}
}
