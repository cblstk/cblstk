package panel

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// seedFabric makes server 1 one that cblstk installed.
const seedFabric = `UPDATE servers SET jar = 'fabric-server-26.3-7.jar', loader = 'fabric', game_version = '26.3', build = '7' WHERE id = 1`

func newEditFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixture(t, seedDemo, seedOther, seedAccess, seedFabric)
}

func TestEdit(t *testing.T) {
	tests := []struct {
		name      string
		by        string
		give      Edit
		want      func(*Server) // what changes of server 1
		wantAudit string        // "" for no row
		wantTasks []string
	}{
		{name: "nothing", by: "owner"},
		{name: "the same name", by: "owner", give: Edit{Name: new("demo")}},
		{
			name: "rename", by: "owner", give: Edit{Name: new("smp")},
			want:      func(s *Server) { s.Name = "smp" },
			wantAudit: "2|1|server_edit|name demo to smp",
		},
		{
			name: "upgrade to a newer version", by: "owner", give: Edit{Game: new("26.4")},
			want: func(s *Server) {
				s.Jar, s.Software.Game = "fabric-server-26.4-7.jar", "26.4"
			},
			wantAudit: "2|1|server_edit|software fabric 26.3 7 to fabric 26.4 7",
			wantTasks: []string{"install 1 fabric-server-26.4-7.jar"},
		},
		{
			name: "everything an admin may", by: "admin",
			give: Edit{Name: new("smp"), JavaPath: new("/opt/java"), JavaArgs: &[]string{"-Xss1M"}, Port: new(25570), MemLimitMB: new(4096)},
			want: func(s *Server) {
				s.Name, s.JavaPath, s.JavaArgs, s.Port, s.MemLimitMB = "smp", "/opt/java", []string{"-Xss1M"}, 25570, 4096
			},
			wantAudit: "1|1|server_edit|name demo to smp, java java to /opt/java, java arguments, port 25565 to 25570, memory 2048 to 4096 MB",
		},
		{
			name: "no java arguments", by: "admin", give: Edit{JavaArgs: &[]string{}},
			want:      func(s *Server) { s.JavaArgs = nil },
			wantAudit: "1|1|server_edit|java arguments",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newEditFixture(t)
			want, err := f.svc.Server(t.Context(), CLI, 1)
			if err != nil {
				t.Fatal(err)
			}
			if tt.want != nil {
				tt.want(&want)
			}
			if err := f.svc.Edit(t.Context(), accessActors[tt.by], 1, tt.give); err != nil {
				t.Fatalf("Edit: %v", err)
			}
			if got, err := f.svc.Server(t.Context(), CLI, 1); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("server = %+v, %v; want %+v", got, err, want)
			}
			if got := f.query(t, `SELECT group_concat(user_id || '|' || server_id || '|' || action || '|' || detail) FROM audit_log`); got != tt.wantAudit {
				t.Errorf("audit = %q, want %q", got, tt.wantAudit)
			}
			if !slices.Equal(f.node.tasks, tt.wantTasks) {
				t.Errorf("node was asked %q, want %q", f.node.tasks, tt.wantTasks)
			}
		})
	}
}

func TestEdit_Refuses(t *testing.T) {
	down := errors.New("source down")
	tests := []struct {
		name      string
		by        string // default admin
		id        int64  // default 1
		give      Edit
		sourceErr error
		task      nodeapi.Task
		wantErr   error
	}{
		{name: "memory by an owner", by: "owner", give: Edit{MemLimitMB: new(4096)}, wantErr: ErrForbidden},
		{name: "port by an owner", by: "owner", give: Edit{Port: new(25570)}, wantErr: ErrForbidden},
		{name: "java by an owner", by: "owner", give: Edit{JavaPath: new("/bin/sh")}, wantErr: ErrForbidden},
		{name: "java arguments by an owner", by: "owner", give: Edit{JavaArgs: &[]string{"-Xss1M"}}, wantErr: ErrForbidden},
		{name: "unchanged memory by an owner", by: "owner", give: Edit{Name: new("smp"), MemLimitMB: new(2048)}, wantErr: ErrForbidden},
		{name: "bad name", give: Edit{Name: new("No")}, wantErr: ErrInvalidServer},
		{name: "bad port", give: Edit{Port: new(0)}, wantErr: ErrInvalidServer},
		{name: "taken name", give: Edit{Name: new("another")}, wantErr: ErrNameTaken},
		{name: "taken port", give: Edit{Port: new(25566)}, wantErr: ErrPortTaken},
		{name: "the build it has", give: Edit{Game: new("26.3")}, wantErr: ErrNotNewer},
		{name: "an older version", give: Edit{Game: new("26.2")}, wantErr: ErrNotNewer},
		{name: "no such version", give: Edit{Game: new("27")}, wantErr: loaders.ErrNoBuild},
		{name: "source down", give: Edit{Name: new("smp"), Game: new("26.4")}, sourceErr: down, wantErr: down},
		{name: "upgrade of a server with its own jar", id: 2, give: Edit{Game: new("26.4")}, wantErr: ErrOwnJar},
		{name: "upgrade during a backup", give: Edit{Game: new("26.4")}, task: nodeapi.TaskBackup, wantErr: nodeapi.ErrBusy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newEditFixture(t)
			f.source.err = tt.sourceErr
			f.node.backups = map[int64]nodeapi.Backups{1: {Task: tt.task}}
			by := accessActors["admin"]
			if tt.by != "" {
				by = accessActors[tt.by]
			}
			id := max(tt.id, 1)
			before, err := f.svc.Server(t.Context(), CLI, id)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.svc.Edit(t.Context(), by, id, tt.give); !errors.Is(err, tt.wantErr) {
				t.Errorf("Edit: %v, want %v", err, tt.wantErr)
			}
			if after, err := f.svc.Server(t.Context(), CLI, id); err != nil || !reflect.DeepEqual(after, before) {
				t.Errorf("server = %+v, %v; want it unchanged", after, err)
			}
			if n := f.query(t, `SELECT count(*) FROM audit_log`); n != "0" || len(f.node.tasks) != 0 {
				t.Errorf("%s audit rows, node asked %q; want neither", n, f.node.tasks)
			}
		})
	}
}

// TestEdit_ByState checks that only a rename, or values that stay the same,
// get past a server that is not stopped.
func TestEdit_ByState(t *testing.T) {
	edits := map[string]Edit{
		"memory": {MemLimitMB: new(4096)}, "port": {Port: new(25570)}, "java": {JavaPath: new("/opt/java")},
		"java arguments": {JavaArgs: &[]string{}}, "version": {Game: new("26.4")},
	}
	for state, stopped := range map[nodeapi.State]bool{
		nodeapi.StateStopped: true, nodeapi.StateCrashed: true, nodeapi.StateSleeping: false,
		nodeapi.StateStarting: false, nodeapi.StateRunning: false, nodeapi.StateStopping: false,
	} {
		t.Run(string(state), func(t *testing.T) {
			f := newEditFixture(t)
			f.node.mu.Lock()
			f.node.live = []nodeapi.Status{{ServerID: 1, State: state}}
			f.node.mu.Unlock()
			if err := f.svc.Edit(t.Context(), CLI, 1, Edit{Name: new("smp"), Port: new(25565), MemLimitMB: new(2048)}); err != nil {
				t.Errorf("rename: %v", err)
			}
			for what, e := range edits {
				err := f.svc.Edit(t.Context(), CLI, 1, e)
				if stopped && err != nil || !stopped && !errors.Is(err, ErrNotStopped) {
					t.Errorf("%s: %v, want allowed %v", what, err, stopped)
				}
			}
		})
	}
}

// TestEdit_OldClashes checks that servers added before ports and directories
// were unique can still be renamed.
func TestEdit_OldClashes(t *testing.T) {
	f := newEditFixture(t)
	if _, err := f.db.ExecContext(t.Context(), `UPDATE servers SET port = 25565, dir = '/srv/demo/inner' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Edit(t.Context(), CLI, 1, Edit{Name: new("smp"), Port: new(25565)}); err != nil {
		t.Errorf("Edit: %v, want only what changes to be checked", err)
	}
}

func TestEdit_InstallRefused(t *testing.T) {
	f := newEditFixture(t)
	f.node.taskErr = nodeapi.ErrBusy
	if err := f.svc.Edit(t.Context(), CLI, 1, Edit{Game: new("26.4")}); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("Edit: %v, want the node's refusal", err)
	}
	// The new version is stored, so that RetryInstall installs it.
	if srv, err := f.svc.Server(t.Context(), CLI, 1); err != nil || srv.Software.Game != "26.4" {
		t.Errorf("software = %v, %v; want 26.4", srv.Software, err)
	}
}

// TestStartWaitsForAnEdit checks that the node never gets a spec from before
// an edit that has begun.
func TestStartWaitsForAnEdit(t *testing.T) {
	f := newEditFixture(t)
	started := make(chan error, 1)
	f.source.onResolve = func() {
		go func() { started <- f.svc.Start(context.Background(), CLI, 1) }()
		select {
		case err := <-started:
			t.Errorf("Start returned %v during the edit", err)
			started <- err
		case <-time.After(50 * time.Millisecond):
		}
	}
	if err := f.svc.Edit(t.Context(), CLI, 1, Edit{Game: new("26.4"), Port: new(25570)}); err != nil {
		t.Fatal(err)
	}
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	if got := f.node.started[0]; got.Port != 25570 || got.Jar != "fabric-server-26.4-7.jar" {
		t.Errorf("started %+v, want the edited spec", got)
	}
}

func TestRetryInstall(t *testing.T) {
	f := newEditFixture(t)
	f.source.build = "8" // out since the install that failed
	if err := f.svc.RetryInstall(t.Context(), accessActors["owner"], 1); err != nil {
		t.Fatalf("RetryInstall: %v", err)
	}
	if want := []string{"install 1 fabric-server-26.3-8.jar"}; !slices.Equal(f.node.tasks, want) {
		t.Errorf("node was asked %q, want %q", f.node.tasks, want)
	}
	srv, err := f.svc.Server(t.Context(), CLI, 1)
	if err != nil || srv.Jar != "fabric-server-26.3-8.jar" || srv.Software.Build != "8" {
		t.Errorf("server = %+v, %v; want the build that is installed", srv, err)
	}
	if got := f.query(t, `SELECT group_concat(user_id || '|' || server_id || '|' || action || '|' || detail) FROM audit_log`); got != "2|1|server_install|fabric 26.3 8" {
		t.Errorf("audit = %q", got)
	}
}

func TestRetryInstall_Refuses(t *testing.T) {
	f := newEditFixture(t)
	if err := f.svc.RetryInstall(t.Context(), CLI, 2); !errors.Is(err, ErrOwnJar) {
		t.Errorf("with its own jar: %v, want ErrOwnJar", err)
	}
	f.node.mu.Lock()
	f.node.live = []nodeapi.Status{{ServerID: 1, State: nodeapi.StateRunning}}
	f.node.mu.Unlock()
	if err := f.svc.RetryInstall(t.Context(), CLI, 1); !errors.Is(err, ErrNotStopped) {
		t.Errorf("while it runs: %v, want ErrNotStopped", err)
	}
	if len(f.node.tasks) != 0 {
		t.Errorf("node was asked %q", f.node.tasks)
	}
}

func TestUpgrades(t *testing.T) {
	tests := []struct {
		name string
		id   int64
		game string
		want string
	}{
		{name: "from the newest: a later build", id: 1, game: "26.4", want: "26.4"},
		{name: "newer ones and its own", id: 1, game: "26.3", want: "26.4 26.3"},
		{name: "a version the loader no longer lists", id: 1, game: "26.1", want: "26.4 26.3 26.2"},
		{name: "its own jar", id: 2, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newEditFixture(t)
			if _, err := f.db.ExecContext(t.Context(), `UPDATE servers SET game_version = ? WHERE id = 1`, tt.game); err != nil {
				t.Fatal(err)
			}
			got, err := f.svc.Upgrades(t.Context(), CLI, tt.id)
			if err != nil || strings.Join(got, " ") != tt.want {
				t.Errorf("Upgrades = %v, %v; want %s", got, err, tt.want)
			}
		})
	}
}
