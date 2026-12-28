package panel

import (
	"cmp"
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// fakeLoaders is a source with one build of each loader for each of games.
type fakeLoaders struct {
	games   []string // newest first
	build   string
	channel loaders.Channel // "" for stable
	err     error           // returned by every lookup when set
	asked   int             // how many lookups there were

	newerErr error // returned by Newer when set

	onResolve func() // called by Resolve when set
}

func (f *fakeLoaders) Versions(context.Context, loaders.Loader) ([]string, error) {
	f.asked++
	return f.games, f.err
}

func (f *fakeLoaders) Resolve(_ context.Context, l loaders.Loader, game string) (loaders.Resolved, error) {
	f.asked++
	if f.onResolve != nil {
		f.onResolve()
	}
	if f.err != nil {
		return loaders.Resolved{}, f.err
	}
	if !slices.Contains(f.games, game) {
		return loaders.Resolved{}, loaders.ErrNoBuild
	}
	p := loaders.Pinned{Loader: l, Game: game, Build: f.build}
	jar, _ := p.Files()
	d, err := nodeapi.ParseDownload("https://maven.neoforged.net/"+jar, jar, "")
	return loaders.Resolved{Pinned: p, Download: d, Channel: cmp.Or(f.channel, loaders.Stable)}, err
}

// Pin has every build of the games, and none that starts with "no".
func (f *fakeLoaders) Pin(ctx context.Context, l loaders.Loader, game, build string) (loaders.Resolved, error) {
	if strings.HasPrefix(build, "no") {
		return loaders.Resolved{}, loaders.ErrNoBuild
	}
	exact := *f
	exact.build, exact.channel = build, loaders.Beta // as Create takes from a pack
	r, err := exact.Resolve(ctx, l, game)
	f.asked = exact.asked
	return r, err
}

// Newer goes by the order of games, then by the build.
func (f *fakeLoaders) Newer(_ context.Context, from, to loaders.Pinned) (bool, error) {
	older, newer := slices.Index(f.games, from.Game), slices.Index(f.games, to.Game)
	return newer < older || newer == older && to.Build > from.Build, f.newerErr
}

func (f *fakeLoaders) Java(context.Context, string) (int, error) { return 25, f.err }

func validCreate() CreateServer {
	return CreateServer{
		Name: "smp", Loader: loaders.Fabric, Game: "26.4", JavaPath: "java",
		Port: 25570, MemLimitMB: 4096, AcceptEULA: true,
	}
}

func TestCreate(t *testing.T) {
	f := newAccessFixture(t)
	cs := validCreate()
	cs.JavaArgs = []string{"-Dmotd=hello world"}
	cs.Owner = "Stranger" // in any case
	got, err := f.svc.Create(t.Context(), accessActors["admin"], cs)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := Server{
		ID: 3, Name: "smp", Dir: serversDir + "/3", Jar: "fabric-server-26.4-7.jar", JavaPath: "java",
		JavaArgs: []string{"-Dmotd=hello world"}, Port: 25570, MemLimitMB: 4096,
		State: nodeapi.StateStopped, Settings: ServerSettings{BackupKeep: 7}, Offsite: true,
		Software: loaders.Pinned{Loader: loaders.Fabric, Game: "26.4", Build: "7"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Create = %+v, want %+v", got, want)
	}
	if want := []string{"install 3 fabric-server-26.4-7.jar"}; !slices.Equal(f.node.tasks, want) {
		t.Errorf("node was asked %q, want %q", f.node.tasks, want)
	}
	if srv, err := f.svc.Server(t.Context(), accessActors["stranger"], 3); err != nil || srv.Role != RoleOwner {
		t.Errorf("the owner's role = %q, %v; want owner", srv.Role, err)
	}
	audit := f.query(t, `SELECT group_concat(user_id || '|' || server_id || '|' || action || '|' || detail, ',') FROM (SELECT * FROM audit_log ORDER BY id)`)
	if want := "1|3|server_create|fabric 26.4 7,1|3|role_grant|stranger owner"; audit != want {
		t.Errorf("audit rows = %q, want %q", audit, want)
	}
}

// TestCreate_ArgsFile checks that an installer's server is started from
// what the installer leaves.
func TestCreate_ArgsFile(t *testing.T) {
	f := newAccessFixture(t)
	cs := validCreate()
	cs.Loader = loaders.NeoForge
	srv, err := f.svc.Create(t.Context(), CLI, cs)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Start(t.Context(), CLI, srv.ID); err != nil {
		t.Fatal(err)
	}
	got := f.node.started[0]
	if got.Jar != "neoforge-7-installer.jar" || got.ArgsFile != "libraries/net/neoforged/neoforge/7/unix_args.txt" {
		t.Errorf("started jar %q, args file %q", got.Jar, got.ArgsFile)
	}
}

func TestCreate_NoOwner(t *testing.T) {
	f := newAccessFixture(t)
	if _, err := f.svc.Create(t.Context(), CLI, validCreate()); err != nil {
		t.Fatal(err)
	}
	if n := f.query(t, `SELECT count(*) FROM server_roles WHERE server_id = 3`); n != "0" {
		t.Errorf("%s roles on the new server, want none", n)
	}
}

// TestCreate_NeverReusesAnID checks that a new server does not get the
// directory of one that is gone.
func TestCreate_NeverReusesAnID(t *testing.T) {
	f := newAccessFixture(t)
	if _, err := f.db.ExecContext(t.Context(), `DELETE FROM servers WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	srv, err := f.svc.Create(t.Context(), CLI, validCreate())
	if err != nil || srv.ID != 3 || srv.Dir != serversDir+"/3" {
		t.Errorf("Create = server %d in %s, %v; want 3 in its own directory", srv.ID, srv.Dir, err)
	}
}

func TestCreate_FirstServer(t *testing.T) {
	f := newFixture(t)
	srv, err := f.svc.Create(t.Context(), CLI, validCreate())
	if err != nil || srv.ID != 1 || srv.Dir != serversDir+"/1" {
		t.Errorf("Create = server %d in %s, %v; want 1", srv.ID, srv.Dir, err)
	}
}

func TestCreate_Refuses(t *testing.T) {
	down := errors.New("source down")
	tests := []struct {
		name      string
		by        string // default admin
		change    func(*CreateServer)
		seed      string
		sourceErr error
		wantErr   error
		wantText  string
		wantAsked bool // the source was asked
	}{
		{name: "an owner of another server", by: "owner", wantErr: ErrForbidden},
		{name: "a stranger", by: "stranger", wantErr: ErrForbidden},
		{name: "no EULA", change: func(cs *CreateServer) { cs.AcceptEULA = false }, wantErr: ErrEULA},
		{name: "bad name", change: func(cs *CreateServer) { cs.Name = "No Spaces" }, wantErr: ErrInvalidServer, wantText: "name"},
		{name: "bad port", change: func(cs *CreateServer) { cs.Port = 0 }, wantErr: ErrInvalidServer, wantText: "port"},
		{name: "bad memory", change: func(cs *CreateServer) { cs.MemLimitMB = 1 }, wantErr: ErrInvalidServer, wantText: "memory"},
		{name: "no java", change: func(cs *CreateServer) { cs.JavaPath = "" }, wantErr: ErrInvalidServer, wantText: "java path"},
		{name: "empty java argument", change: func(cs *CreateServer) { cs.JavaArgs = []string{""} }, wantErr: ErrInvalidServer, wantText: "java args"},
		{name: "no build", change: func(cs *CreateServer) { cs.Game = "26.5" }, wantErr: loaders.ErrNoBuild, wantAsked: true},
		{name: "source down", sourceErr: down, wantErr: down, wantAsked: true},
		{name: "taken name", change: func(cs *CreateServer) { cs.Name = "demo" }, wantErr: ErrNameTaken, wantAsked: true},
		{name: "taken port", change: func(cs *CreateServer) { cs.Port = 25565 }, wantErr: ErrPortTaken, wantAsked: true},
		{name: "taken directory", seed: `UPDATE servers SET dir = '` + serversDir + `/3' WHERE id = 2`, wantErr: ErrDirTaken, wantAsked: true},
		{name: "unknown owner", change: func(cs *CreateServer) { cs.Owner = "nobody" }, wantErr: ErrUserNotFound, wantAsked: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newAccessFixture(t)
			if _, err := f.db.ExecContext(t.Context(), tt.seed); err != nil {
				t.Fatal(err)
			}
			f.source.err = tt.sourceErr
			cs := validCreate()
			if tt.change != nil {
				tt.change(&cs)
			}
			by := accessActors["admin"]
			if tt.by != "" {
				by = accessActors[tt.by]
			}
			_, err := f.svc.Create(t.Context(), by, cs)
			if !errors.Is(err, tt.wantErr) || !strings.Contains(err.Error(), tt.wantText) {
				t.Errorf("Create: %v, want %v about %q", err, tt.wantErr, tt.wantText)
			}
			if asked := f.source.asked > 0; asked != tt.wantAsked {
				t.Errorf("source asked: %v, want %v", asked, tt.wantAsked)
			}
			// All or nothing: no server, no role, no audit row, no install.
			if n := f.query(t, `SELECT (SELECT count(*) FROM servers) || '|' || (SELECT count(*) FROM server_roles) || '|' || (SELECT count(*) FROM audit_log)`); n != "2|3|0" {
				t.Errorf("servers|roles|audit rows = %s, want 2|3|0", n)
			}
			if len(f.node.tasks) != 0 {
				t.Errorf("node was asked %q", f.node.tasks)
			}
		})
	}
}

// TestCreate_InstallRefused checks that a server whose install the node did
// not start is still there, to install again.
func TestCreate_InstallRefused(t *testing.T) {
	f := newAccessFixture(t)
	f.node.err = nodeapi.ErrBusy
	srv, err := f.svc.Create(t.Context(), CLI, validCreate())
	if !errors.Is(err, nodeapi.ErrBusy) || srv.ID != 3 {
		t.Errorf("Create = server %d, %v; want server 3 and the node's refusal", srv.ID, err)
	}
	if _, err := f.svc.Server(t.Context(), CLI, 3); err != nil {
		t.Errorf("the server is gone: %v", err)
	}
}

func TestVersions(t *testing.T) {
	f := newAccessFixture(t)
	got, err := f.svc.Versions(t.Context(), accessActors["admin"], loaders.Paper)
	if err != nil || !slices.Equal(got, f.source.games) {
		t.Errorf("Versions = %v, %v; want %v", got, err, f.source.games)
	}
	f.source.asked = 0
	if _, err := f.svc.Versions(t.Context(), accessActors["owner"], loaders.Paper); !errors.Is(err, ErrForbidden) || f.source.asked != 0 {
		t.Errorf("Versions by an owner: %v after %d lookups, want ErrForbidden after none", err, f.source.asked)
	}
}

func TestJava(t *testing.T) {
	f := newAccessFixture(t)
	if got, err := f.svc.Java(t.Context(), "26.4"); err != nil || got != 25 {
		t.Errorf("Java = %d, %v; want 25", got, err)
	}
}

// TestUnstableBuilds: a build that is not stable is installed once whoever
// asks for it accepts that, and only then. Installing again asks nothing.
func TestUnstableBuilds(t *testing.T) {
	cs := validCreate()
	accepted := cs
	accepted.AcceptUnstable = true
	tests := []struct {
		name    string
		do      func(context.Context, *Service) error
		refused bool
	}{
		{name: "create", refused: true, do: func(ctx context.Context, s *Service) error { _, err := s.Create(ctx, CLI, cs); return err }},
		{name: "create, accepted", do: func(ctx context.Context, s *Service) error { _, err := s.Create(ctx, CLI, accepted); return err }},
		{name: "upgrade", refused: true, do: func(ctx context.Context, s *Service) error { return s.Edit(ctx, CLI, 1, Edit{Game: new("26.4")}) }},
		{name: "upgrade, accepted", do: func(ctx context.Context, s *Service) error {
			return s.Edit(ctx, CLI, 1, Edit{Game: new("26.4"), AcceptUnstable: true})
		}},
		{name: "install again", do: func(ctx context.Context, s *Service) error { return s.RetryInstall(ctx, CLI, 1) }},
	}
	for _, tt := range tests {
		for _, channel := range []loaders.Channel{loaders.Unrecommended, loaders.Beta, loaders.Alpha} {
			t.Run(tt.name+"/"+string(channel), func(t *testing.T) {
				f := newEditFixture(t)
				f.source.channel = channel
				err := tt.do(t.Context(), f.svc)
				if !tt.refused {
					if err != nil || len(f.node.tasks) != 1 {
						t.Errorf("%v, node asked %q; want one install", err, f.node.tasks)
					}
					return
				}
				message, _ := Refusal(err)
				if !errors.Is(err, ErrUnstable) || !strings.Contains(message, "fabric 26.4 7 is "+string(channel)) {
					t.Errorf("%v, told as %q; want ErrUnstable, and which build is %s", err, message, channel)
				}
				if n := f.query(t, `SELECT (SELECT count(*) FROM servers) || '|' || (SELECT count(*) FROM audit_log)`); n != "2|0" || len(f.node.tasks) != 0 {
					t.Errorf("servers|audit rows = %s, node asked %q; want 2|0 and nothing", n, f.node.tasks)
				}
			})
		}
	}
	f := newEditFixture(t)
	f.source.channel = loaders.Alpha
	if err := f.svc.Edit(t.Context(), CLI, 1, Edit{Game: new("26.3")}); !errors.Is(err, ErrNotNewer) {
		t.Errorf("the build it has: %v, want ErrNotNewer before anything to accept", err)
	}
	if got, err := f.svc.Channel(t.Context(), loaders.Paper, "26.4"); err != nil || got != loaders.Alpha {
		t.Errorf("Channel = %q, %v; want alpha", got, err)
	}
}

// TestSourceErrors checks that every lookup tells a source that is down from
// one that answers no.
func TestSourceErrors(t *testing.T) {
	down := errors.New("dial tcp: no route to host")
	lookups := map[string]func(*Service) error{
		"Create":       func(s *Service) error { _, err := s.Create(t.Context(), CLI, validCreate()); return err },
		"Edit":         func(s *Service) error { return s.Edit(t.Context(), CLI, 1, Edit{Game: new("26.4")}) },
		"RetryInstall": func(s *Service) error { return s.RetryInstall(t.Context(), CLI, 1) },
		"Versions":     func(s *Service) error { _, err := s.Versions(t.Context(), CLI, loaders.Paper); return err },
		"Upgrades":     func(s *Service) error { _, err := s.Upgrades(t.Context(), CLI, 1); return err },
		"Java":         func(s *Service) error { _, err := s.Java(t.Context(), "26.4"); return err },
		"Channel":      func(s *Service) error { _, err := s.Channel(t.Context(), loaders.Paper, "26.4"); return err },
	}
	for name, do := range lookups {
		t.Run(name, func(t *testing.T) {
			f := newEditFixture(t)
			for _, tt := range []struct {
				give       error
				wantSource bool
			}{{down, true}, {loaders.ErrNoBuild, false}, {loaders.ErrUnknownLoader, false}} {
				f.source.err = tt.give
				if err := do(f.svc); !errors.Is(err, tt.give) || errors.Is(err, ErrSource) != tt.wantSource {
					t.Errorf("%v: %v, want an ErrSource: %v", tt.give, err, tt.wantSource)
				}
			}
		})
	}
	// Newer is asked only after Resolve has answered.
	f := newEditFixture(t)
	f.source.newerErr = down
	if err := f.svc.Edit(t.Context(), CLI, 1, Edit{Game: new("26.4")}); !errors.Is(err, ErrSource) {
		t.Errorf("Newer down: %v, want ErrSource", err)
	}
}

func TestFreePort(t *testing.T) {
	tests := []struct {
		name string
		seed string
		want int
	}{
		{name: "after the taken ones", want: 25567},
		{name: "a gap", seed: `UPDATE servers SET port = 25570 WHERE id = 2`, want: 25566},
		{name: "the first", seed: `UPDATE servers SET port = 80 WHERE id = 1`, want: 25565},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newAccessFixture(t)
			if _, err := f.db.ExecContext(t.Context(), tt.seed); err != nil {
				t.Fatal(err)
			}
			if got, err := f.svc.FreePort(t.Context(), accessActors["admin"]); err != nil || got != tt.want {
				t.Errorf("FreePort = %d, %v; want %d", got, err, tt.want)
			}
		})
	}
	f := newAccessFixture(t)
	if port, err := f.svc.FreePort(t.Context(), accessActors["owner"]); !errors.Is(err, ErrForbidden) || port != 0 {
		t.Errorf("FreePort by an owner = %d, %v; want ErrForbidden", port, err)
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if port, err := f.svc.FreePort(gone, accessActors["admin"]); !errors.Is(err, context.Canceled) || port != 0 {
		t.Errorf("FreePort for a request that is gone = %d, %v; want its error", port, err)
	}
}
