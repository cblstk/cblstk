package panel

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// The access fixture's users: root is an admin with no role; owner,
// operator and viewer have those roles on server 1 (demo); stranger has
// none. Server 2 (another) has no roles.
const seedAccess = `INSERT INTO users (id, username, password_hash, is_admin) VALUES
	(1, 'root', 'x', 1), (2, 'owner', 'x', 0), (3, 'operator', 'x', 0), (4, 'viewer', 'x', 0), (5, 'stranger', 'x', 0);
	INSERT INTO server_roles (user_id, server_id, role) VALUES (2, 1, 'owner'), (3, 1, 'operator'), (4, 1, 'viewer')`

var accessActors = map[string]Actor{
	"admin":    {UserID: 1, Admin: true},
	"owner":    {UserID: 2},
	"operator": {UserID: 3},
	"viewer":   {UserID: 4},
	"stranger": {UserID: 5},
}

func newAccessFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixture(t, seedDemo, seedOther, seedAccess)
}

// TestServerAccess checks every action on server 1 against every kind of
// actor: viewing needs any role, controlling needs operator, admins need
// none, and a user with no role cannot tell the server exists.
func TestServerAccess(t *testing.T) {
	view := map[string]error{"admin": nil, "owner": nil, "operator": nil, "viewer": nil, "stranger": ErrNotFound}
	control := map[string]error{"admin": nil, "owner": nil, "operator": nil, "viewer": ErrForbidden, "stranger": ErrNotFound}
	own := map[string]error{"admin": nil, "owner": nil, "operator": ErrForbidden, "viewer": ErrForbidden, "stranger": ErrNotFound}
	admin := map[string]error{"admin": nil, "owner": ErrForbidden, "operator": ErrForbidden, "viewer": ErrForbidden, "stranger": ErrNotFound}
	name, err := nodeapi.ParseBackupName("20261215T103000Z-manual")
	if err != nil {
		t.Fatal(err)
	}
	file := filePath(t, "a.txt")
	actions := []struct {
		name string
		do   func(context.Context, *Service, Actor) error
		want map[string]error
	}{
		{name: "Server", want: view, do: func(ctx context.Context, s *Service, by Actor) error {
			_, err := s.Server(ctx, by, 1)
			return err
		}},
		{name: "Console", want: view, do: func(ctx context.Context, s *Service, by Actor) error {
			_, _, err := s.Console(ctx, by, 1)
			return err
		}},
		{name: "Stats", want: view, do: func(ctx context.Context, s *Service, by Actor) error {
			_, err := s.Stats(ctx, by, 1)
			return err
		}},
		{name: "Start", want: control, do: func(ctx context.Context, s *Service, by Actor) error { return s.Start(ctx, by, 1) }},
		{name: "Stop", want: control, do: func(ctx context.Context, s *Service, by Actor) error { return s.Stop(ctx, by, 1) }},
		{name: "SendCommand", want: control, do: func(ctx context.Context, s *Service, by Actor) error {
			return s.SendCommand(ctx, by, 1, "list")
		}},
		{name: "Backups", want: control, do: func(ctx context.Context, s *Service, by Actor) error {
			_, err := s.Backups(ctx, by, 1)
			return err
		}},
		{name: "BackUp", want: control, do: func(ctx context.Context, s *Service, by Actor) error { return s.BackUp(ctx, by, 1) }},
		{name: "OpenBackup", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			r, err := s.OpenBackup(ctx, by, 1, name)
			if err == nil {
				err = r.Close()
			}
			return err
		}},
		{name: "Restore", want: own, do: func(ctx context.Context, s *Service, by Actor) error { return s.Restore(ctx, by, 1, name) }},
		{name: "DeleteBackup", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			return s.DeleteBackup(ctx, by, 1, name)
		}},
		{name: "Copies", want: control, do: func(ctx context.Context, s *Service, by Actor) error {
			_, err := s.Copies(ctx, by, 1)
			return err
		}},
		{name: "SwitchCopying", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			return s.SwitchCopying(ctx, by, 1, false)
		}},
		{name: "SetSettings", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			return s.SetSettings(ctx, by, 1, ServerSettings{SleepAfterMin: 10, BackupEveryH: 6, BackupKeep: 3})
		}},
		{name: "rename", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			return s.Edit(ctx, by, 1, Edit{Name: new("smp")})
		}},
		{name: "upgrade", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			return s.Edit(ctx, by, 1, Edit{Game: new("26.4")})
		}},
		{name: "Edit memory", want: admin, do: func(ctx context.Context, s *Service, by Actor) error {
			return s.Edit(ctx, by, 1, Edit{MemLimitMB: new(4096)})
		}},
		{name: "Delete", want: admin, do: func(ctx context.Context, s *Service, by Actor) error { return s.Delete(ctx, by, 1, "demo") }},
		{name: "RetryInstall", want: own, do: func(ctx context.Context, s *Service, by Actor) error { return s.RetryInstall(ctx, by, 1) }},
		{name: "Files", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			_, err := s.Files(ctx, by, 1, nodeapi.FilePath{})
			return err
		}},
		{name: "Download", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			return s.Download(ctx, by, 1, file, func(int64) (io.Writer, error) { return io.Discard, nil })
		}},
		{name: "OpenText", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			_, err := s.OpenText(ctx, by, 1, file)
			return err
		}},
		{name: "SaveText", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			return s.SaveText(ctx, by, 1, file, Text{Content: "x", Sum: sumOf("a")})
		}},
		{name: "Upload", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			return s.Upload(ctx, by, 1, file, true, strings.NewReader("x"))
		}},
		{name: "MakeDir", want: own, do: func(ctx context.Context, s *Service, by Actor) error { return s.MakeDir(ctx, by, 1, file) }},
		{name: "MoveFile", want: own, do: func(ctx context.Context, s *Service, by Actor) error { return s.MoveFile(ctx, by, 1, file, file) }},
		{name: "RemoveFile", want: own, do: func(ctx context.Context, s *Service, by Actor) error { return s.RemoveFile(ctx, by, 1, file) }},
		{name: "Properties", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			_, err := s.Properties(ctx, by, 1)
			return err
		}},
		{name: "SetProperties", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			return s.SetProperties(ctx, by, 1, "", map[string]string{"motd": "x"})
		}},
		{name: "CleanUp", want: own, do: func(ctx context.Context, s *Service, by Actor) error { return s.CleanUp(ctx, by, 1) }},
		{name: "Upgrades", want: own, do: func(ctx context.Context, s *Service, by Actor) error {
			_, err := s.Upgrades(ctx, by, 1)
			return err
		}},
	}
	for _, act := range actions {
		for who, want := range act.want {
			t.Run(act.name+"/"+who, func(t *testing.T) {
				f := withFiles(t, map[string]string{"a.txt": "a"})
				err := act.do(t.Context(), f.svc, accessActors[who])
				if !errors.Is(err, want) || (want == nil && err != nil) {
					t.Errorf("%s by %s: %v, want %v", act.name, who, err, want)
				}
				f.node.mu.Lock()
				defer f.node.mu.Unlock()
				if reached := len(f.node.started) + len(f.node.stopped) + len(f.node.commands) + len(f.node.tasks) + len(f.node.updates); want != nil && reached != 0 {
					t.Errorf("%s by %s reached the node", act.name, who)
				}
			})
		}
	}
}

func TestServers_ByActor(t *testing.T) {
	f := newAccessFixture(t)
	tests := []struct {
		who  string
		want string // name:role of each server listed
	}{
		{who: "admin", want: "another:,demo:"},
		{who: "owner", want: "demo:owner"},
		{who: "viewer", want: "demo:viewer"},
		{who: "stranger", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.who, func(t *testing.T) {
			list, err := f.svc.Servers(t.Context(), accessActors[tt.who])
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, s := range list {
				got = append(got, s.Name+":"+string(s.Role))
			}
			if strings.Join(got, ",") != tt.want {
				t.Errorf("Servers = %q, want %q", strings.Join(got, ","), tt.want)
			}
		})
	}
	srv, err := f.svc.Server(t.Context(), accessActors["operator"], 1)
	if err != nil || srv.Role != RoleOperator {
		t.Errorf("Server by the operator: role %q, %v; want operator", srv.Role, err)
	}
}

func TestServerActions_Audit(t *testing.T) {
	f := newAccessFixture(t)
	ctx := t.Context()
	op := accessActors["operator"]
	for _, err := range []error{f.svc.Start(ctx, op, 1), f.svc.SendCommand(ctx, op, 1, "say hi"), f.svc.Stop(ctx, CLI, 1)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	_ = f.svc.Start(ctx, accessActors["viewer"], 1) // refused: no row
	f.node.err = errors.New("node down")
	_ = f.svc.Stop(ctx, op, 1) // failed: no row
	got := scalar(t, f.db, `SELECT group_concat(coalesce(user_id, 'cli') || '|' || server_id || '|' || action || '|' || detail, ',')
		FROM (SELECT * FROM audit_log ORDER BY id)`)
	if want := "3|1|server_start|,3|1|server_command|say hi,cli|1|server_stop|"; got != want {
		t.Errorf("audit rows = %q, want %q", got, want)
	}
}

func TestCan(t *testing.T) {
	tests := []struct {
		giveAdmin bool
		giveRole  Role
		giveMin   Role
		want      bool
	}{
		{giveAdmin: true, giveRole: "", giveMin: RoleOwner, want: true},
		{giveRole: RoleOwner, giveMin: RoleOwner, want: true},
		{giveRole: RoleOwner, giveMin: RoleViewer, want: true},
		{giveRole: RoleOperator, giveMin: RoleOperator, want: true},
		{giveRole: RoleOperator, giveMin: RoleOwner, want: false},
		{giveRole: RoleViewer, giveMin: RoleViewer, want: true},
		{giveRole: RoleViewer, giveMin: RoleOperator, want: false},
		{giveRole: "", giveMin: RoleViewer, want: false},
		{giveRole: "admin", giveMin: RoleViewer, want: false},
		{giveRole: RoleOwner, giveMin: "", want: false},
	}
	for _, tt := range tests {
		if got := Can(Actor{Admin: tt.giveAdmin}, tt.giveRole, tt.giveMin); got != tt.want {
			t.Errorf("Can(admin %v, %q, %q) = %v, want %v", tt.giveAdmin, tt.giveRole, tt.giveMin, got, tt.want)
		}
	}
}

// TestServerActions_AuditFailure checks that an action that happened stands
// when its audit row cannot be written, and that the failure is logged.
func TestServerActions_AuditFailure(t *testing.T) {
	f := newAccessFixture(t)
	if _, err := f.db.ExecContext(t.Context(), `DROP TABLE audit_log`); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Start(t.Context(), CLI, 1); err != nil {
		t.Fatalf("Start = %v, want the action to stand", err)
	}
	if !strings.Contains(f.logs.String(), "record server action") {
		t.Errorf("logs = %q, want the audit failure", f.logs.String())
	}
}
