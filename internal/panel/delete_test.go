package panel

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// seedHistory gives server 1 two runs, the second not recorded as ended,
// and a second owner; both servers have a run and an audit row.
const seedHistory = `INSERT INTO usage (server_id, started_at, stopped_at, mem_limit_mb) VALUES
	(1, '2026-12-01T10:00:00.000Z', '2026-12-01T12:00:00.000Z', 1024),
	(1, '2026-12-02T10:00:00.000Z', NULL, 2048),
	(2, '2026-12-03T10:00:00.000Z', '2026-12-03T11:00:00.000Z', 1024);
	INSERT INTO audit_log (user_id, server_id, action) VALUES (2, 1, 'server_start'), (1, 2, 'server_start');
	INSERT INTO server_roles (user_id, server_id, role) VALUES (5, 1, 'owner')`

func newDeleteFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, seedDemo, seedOther, seedAccess)
	// After the service has reconciled, or it would close the open run.
	if _, err := f.db.ExecContext(t.Context(), seedHistory); err != nil {
		t.Fatal(err)
	}
	f.svc.now = func() time.Time { return time.Date(2026, 12, 2, 13, 0, 0, 0, time.UTC) }
	return f
}

func TestDelete(t *testing.T) {
	f := newDeleteFixture(t)
	if err := f.svc.Delete(t.Context(), accessActors["admin"], 1, "demo"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if want := []string{"delete server 1"}; !slices.Equal(f.node.tasks, want) {
		t.Errorf("node was asked %q, want %q", f.node.tasks, want)
	}
	if _, err := f.svc.Server(t.Context(), CLI, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("Server after: %v, want ErrNotFound", err)
	}
	for q, want := range map[string]string{
		`SELECT group_concat(server_id || '|' || server_name || '|' || owners || '|' || started_at || '|' || stopped_at || '|' || mem_limit_mb, ' ')
			FROM (SELECT * FROM deleted_usage ORDER BY started_at)`: "1|demo|owner,stranger|2026-12-01T10:00:00.000Z|2026-12-01T12:00:00.000Z|1024" +
			" 1|demo|owner,stranger|2026-12-02T10:00:00.000Z|2026-12-02T13:00:00.000Z|2048",
		`SELECT count(*) FROM usage WHERE server_id = 1`:                                                                      "0",
		`SELECT count(*) FROM audit_log WHERE server_id = 1`:                                                                  "0",
		`SELECT count(*) FROM server_roles WHERE server_id = 1`:                                                               "0",
		`SELECT user_id || '|' || coalesce(server_id, 'none') || '|' || detail FROM audit_log WHERE action = 'server_delete'`: "1|none|1 demo",
		// The other server keeps everything.
		`SELECT (SELECT count(*) FROM servers) || '|' || (SELECT count(*) FROM usage) || '|' || (SELECT count(*) FROM audit_log WHERE server_id = 2)`: "1|1|1",
	} {
		if got := f.query(t, q); got != want {
			t.Errorf("%s\n = %q, want %q", q, got, want)
		}
	}
	// The name is free again, the id is not.
	cs := validCreate()
	cs.Name = "demo"
	if srv, err := f.svc.Create(t.Context(), CLI, cs); err != nil || srv.ID != 3 {
		t.Errorf("Create with the same name = server %d, %v; want 3", srv.ID, err)
	}
}

func TestDelete_NeverRanWithoutOwners(t *testing.T) {
	f := newFixture(t, seedDemo)
	if err := f.svc.Delete(t.Context(), CLI, 1, "demo"); err != nil {
		t.Fatal(err)
	}
	if got := f.query(t, `SELECT (SELECT count(*) FROM servers) || '|' || (SELECT count(*) FROM deleted_usage)`); got != "0|0" {
		t.Errorf("servers|deleted usage = %s, want 0|0", got)
	}
}

func TestDelete_NoOwners(t *testing.T) {
	f := newDeleteFixture(t)
	if err := f.svc.Delete(t.Context(), CLI, 2, "another"); err != nil {
		t.Fatal(err)
	}
	if got := f.query(t, `SELECT server_name || '|' || owners FROM deleted_usage`); got != "another|" {
		t.Errorf("deleted usage = %q, want no owner", got)
	}
}

func TestDelete_Refuses(t *testing.T) {
	broken := errors.New("disk on fire")
	tests := []struct {
		name      string
		confirm   string // default demo
		state     nodeapi.State
		otherDir  string // server 2's, if set
		nodeErr   error
		wantErr   error
		wantAsked bool // the node was asked
	}{
		{name: "another name", confirm: "another", wantErr: ErrNotConfirmed},
		{name: "the name in upper case", confirm: "Demo", wantErr: ErrNotConfirmed},
		{name: "starting", state: nodeapi.StateStarting, wantErr: ErrNotStopped},
		{name: "running", state: nodeapi.StateRunning, wantErr: ErrNotStopped},
		{name: "stopping", state: nodeapi.StateStopping, wantErr: ErrNotStopped},
		{name: "a server inside its directory", otherDir: "/srv/demo/inner", wantErr: ErrDirTaken},
		{name: "inside another server's directory", otherDir: "/srv", wantErr: ErrDirTaken},
		{name: "a directory shared with another server", otherDir: "/srv/demo", wantErr: ErrDirTaken},
		{name: "the node fails", nodeErr: broken, wantErr: broken, wantAsked: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newDeleteFixture(t)
			f.node.mu.Lock()
			f.node.taskErr = tt.nodeErr
			if tt.state != "" {
				f.node.live = []nodeapi.Status{{ServerID: 1, State: tt.state}}
			}
			f.node.mu.Unlock()
			if tt.otherDir != "" {
				if _, err := f.db.ExecContext(t.Context(), `UPDATE servers SET dir = ? WHERE id = 2`, tt.otherDir); err != nil {
					t.Fatal(err)
				}
			}
			confirm := "demo"
			if tt.confirm != "" {
				confirm = tt.confirm
			}
			if err := f.svc.Delete(t.Context(), CLI, 1, confirm); !errors.Is(err, tt.wantErr) {
				t.Errorf("Delete: %v, want %v", err, tt.wantErr)
			}
			if asked := len(f.node.tasks) > 0; asked != tt.wantAsked {
				t.Errorf("node asked: %v, want %v", asked, tt.wantAsked)
			}
			if got := f.query(t, `SELECT (SELECT count(*) FROM servers) || '|' || (SELECT count(*) FROM usage) || '|' || (SELECT count(*) FROM deleted_usage) || '|' || (SELECT count(*) FROM audit_log)`); got != "2|3|0|2" {
				t.Errorf("servers|usage|deleted usage|audit = %s, want 2|3|0|2", got)
			}
		})
	}
}

func TestDelete_Idle(t *testing.T) {
	for _, state := range []nodeapi.State{nodeapi.StateStopped, nodeapi.StateCrashed, nodeapi.StateSleeping} {
		f := newDeleteFixture(t)
		f.node.mu.Lock()
		f.node.live = []nodeapi.Status{{ServerID: 1, State: state}}
		f.node.mu.Unlock()
		if err := f.svc.Delete(t.Context(), CLI, 1, "demo"); err != nil {
			t.Errorf("Delete of a %s server: %v", state, err)
		}
	}
}

// TestDelete_BrowserGone checks that a browser that goes away does
// not leave a server half deleted.
func TestDelete_BrowserGone(t *testing.T) {
	f := newDeleteFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	f.node.onDelete = cancel
	if err := f.svc.Delete(ctx, CLI, 1, "demo"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if n := f.query(t, `SELECT count(*) FROM servers WHERE id = 1`); n != "0" {
		t.Error("the server's files are gone, but not its row")
	}
	if strings.Contains(f.logs.String(), "ERROR") {
		t.Errorf("logs = %s", f.logs)
	}
}
