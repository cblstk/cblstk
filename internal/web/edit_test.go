package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

func (f *fakePanel) Edit(ctx context.Context, by panel.Actor, id int64, e panel.Edit) error {
	if _, err := f.Server(ctx, by, id); err != nil {
		return err
	}
	f.edits = append(f.edits, e)
	return f.editErr
}

func (f *fakePanel) RetryInstall(ctx context.Context, by panel.Actor, id int64) error {
	if _, err := f.Server(ctx, by, id); err != nil {
		return err
	}
	f.edits = append(f.edits, panel.Edit{})
	return f.editErr
}

func (f *fakePanel) Upgrades(ctx context.Context, by panel.Actor, id int64) ([]string, error) {
	srv, err := f.Server(ctx, by, id)
	if err != nil {
		return nil, err
	}
	if !panel.Can(by, srv.Role, panel.RoleOwner) {
		return nil, panel.ErrForbidden
	}
	return []string{"26.4", "26.3"}, f.sourceErr
}

// fabricPanel is demoPanel with server 1 stopped and installed by cblstk,
// role the user's on it.
func fabricPanel(role panel.Role) *fakePanel {
	p := demoPanel()
	p.servers[0].State, p.servers[0].Role = nodeapi.StateStopped, role
	p.servers[0].JavaPath, p.servers[0].JavaArgs = "/opt/java", []string{"-Xss1M", "-Dx=y"}
	p.servers[0].Software = loaders.Pinned{Loader: loaders.Fabric, Game: "26.3", Build: "0.19.5+1.1.1"}
	return p
}

func panelHandler(p Panel) func(*slog.Logger) http.Handler {
	return func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, &fakeAccounts{}, log) }
}

func TestServerSection_ByRole(t *testing.T) {
	const owner, admin = `data-testid="server-edit"`, `data-testid="server-machine"`
	tests := []struct {
		name      string
		token     string
		role      panel.Role
		wantOwner bool
		wantAdmin bool
	}{
		{name: "admin", token: goodToken, wantOwner: true, wantAdmin: true},
		{name: "owner", token: bobToken, role: panel.RoleOwner, wantOwner: true},
		{name: "operator", token: bobToken, role: panel.RoleOperator},
		{name: "viewer", token: bobToken, role: panel.RoleViewer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, _ := serveAs(tt.token, fabricPanel(tt.role), http.MethodGet, "/servers/1", false)
			body := rec.Body.String()
			if got := strings.Contains(body, owner); got != tt.wantOwner {
				t.Errorf("server section shown: %v, want %v", got, tt.wantOwner)
			}
			if got := strings.Contains(body, admin); got != tt.wantAdmin {
				t.Errorf("machine form shown: %v, want %v", got, tt.wantAdmin)
			}
			wantBody(t, body, `data-testid="software-label">Fabric 26.3 (build 0.19.5+1.1.1)`)
			if tt.wantOwner {
				wantBody(t, body, `name="name" value="demo"`, `data-testid="install"`, `href="/servers/1?upgrade=show"`, `hx-get="/servers/1/upgrades"`)
			}
			if tt.wantAdmin {
				wantBody(t, body, `name="memory" min="512" max="65536" value="2048"`, `name="port" min="1" max="65535" value="25565"`,
					`name="java" value="/opt/java"`, `name="java_args" value="-Xss1M -Dx=y"`)
			}
		})
	}
}

// TestServerSection_OwnJar checks that a server with a jar of its own is
// offered nothing cblstk can't do for it.
func TestServerSection_OwnJar(t *testing.T) {
	rec, _ := serve(demoPanel(), http.MethodGet, "/servers/1", false)
	body := rec.Body.String()
	wantBody(t, body, `name="name" value="demo"`)
	for _, not := range []string{`data-testid="install"`, "upgrade", "software-label"} {
		if strings.Contains(body, not) {
			t.Errorf("body contains %q", not)
		}
	}
}

func TestInstallView(t *testing.T) {
	at := time.Date(2026, 12, 22, 9, 5, 0, 0, time.UTC)
	owner := panel.Actor{UserID: 2}
	srv := fabricPanel(panel.RoleOwner).servers[0]
	tests := []struct {
		name        string
		state       nodeapi.State
		role        panel.Role
		give        nodeapi.Backups
		err         error
		wantTask    string
		wantFailed  string
		wantRefresh string
		wantRetry   string
	}{
		{name: "idle", wantRefresh: "server-state from:body", wantRetry: "Install again"},
		{name: "crashed", state: nodeapi.StateCrashed, wantRefresh: "server-state from:body", wantRetry: "Install again"},
		{name: "running", state: nodeapi.StateRunning, wantRefresh: "server-state from:body"},
		{name: "sleeping", state: nodeapi.StateSleeping, wantRefresh: "server-state from:body"},
		{name: "an operator", role: panel.RoleOperator, wantRefresh: "server-state from:body"},
		{
			name: "installing", give: nodeapi.Backups{Task: nodeapi.TaskInstall, Last: nodeapi.LastTask{Task: nodeapi.TaskInstall, At: at, Failed: true}},
			wantTask: "Installing Fabric 26.3 (build 0.19.5+1.1.1)...", wantRefresh: "every 2s, server-state from:body",
		},
		{name: "backing up", give: nodeapi.Backups{Task: nodeapi.TaskBackup}, wantRefresh: "every 2s, server-state from:body"},
		{
			name: "failed", give: nodeapi.Backups{Last: nodeapi.LastTask{Task: nodeapi.TaskInstall, At: at, Failed: true}},
			wantFailed: "Install failed, at 2026-12-22 09:05 UTC.", wantRefresh: "server-state from:body", wantRetry: "Retry",
		},
		{
			name: "a failed backup", give: nodeapi.Backups{Last: nodeapi.LastTask{Task: nodeapi.TaskBackup, At: at, Failed: true}},
			wantRefresh: "server-state from:body", wantRetry: "Install again",
		},
		{name: "node down", err: errors.New("down"), wantRefresh: "server-state from:body", wantRetry: "Install again"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := srv
			if tt.state != "" {
				s.State = tt.state
			}
			if tt.role != "" {
				s.Role = tt.role
			}
			v := installView(owner, s, tt.give)
			if v.Task != tt.wantTask || v.Failed != tt.wantFailed || v.Refresh != tt.wantRefresh || v.Retry != tt.wantRetry || v.URL != "/servers/1/install" {
				t.Errorf("installView = %+v", v)
			}
		})
	}
}

func TestInstall(t *testing.T) {
	tests := []struct {
		name     string
		htmx     bool
		err      error
		wantCode int
		want     []string
	}{
		{name: "htmx", htmx: true, wantCode: http.StatusOK, want: []string{`<section id="server-install"`}},
		{name: "plain", wantCode: http.StatusOK, want: []string{"<title>", `id="server-install"`}},
		{name: "not stopped", htmx: true, err: panel.ErrNotStopped, wantCode: http.StatusOK, want: []string{`data-testid="install-error">Stop the server first.`}},
		{name: "source down", htmx: true, err: fmt.Errorf("%w: dial", panel.ErrSource), wantCode: http.StatusOK, want: []string{"can&#39;t be read right now"}},
		{name: "forbidden", err: panel.ErrForbidden, wantCode: http.StatusForbidden},
		{name: "node failure", err: errors.New("disk on fire"), wantCode: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel(panel.RoleOwner)
			p.editErr = tt.err
			header := http.Header{}
			if tt.htmx {
				header.Set("HX-Request", "true")
			}
			rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/install", bobToken, url.Values{}, header)
			if rec.Code != tt.wantCode || len(p.edits) != 1 || strings.Contains(rec.Body.String(), "fire") {
				t.Errorf("status %d after %d calls: %s; want %d", rec.Code, len(p.edits), rec.Body, tt.wantCode)
			}
			wantBody(t, rec.Body.String(), tt.want...)
			if tt.htmx && strings.Contains(rec.Body.String(), "<title>") {
				t.Error("htmx got the whole page")
			}
		})
	}
	for _, err := range []error{nil, errors.New("disk on fire")} {
		p := fabricPanel("")
		p.backupsErr = err
		rec, logs := serve(p, http.MethodGet, "/servers/1/install", true)
		wantBody(t, rec.Body.String(), `<section id="server-install"`, `data-testid="install-again"`)
		if got := strings.Contains(logs, "install status"); got != (err != nil) {
			t.Errorf("logs = %q after %v", logs, err)
		}
	}
	if rec, _ := serveAs(bobToken, fabricPanel(panel.RoleViewer), http.MethodGet, "/servers/1/install", true); rec.Code != http.StatusForbidden {
		t.Errorf("block for a viewer: status %d, want 403", rec.Code)
	}
}

func TestUpgrades(t *testing.T) {
	rec, _ := serveAs(bobToken, fabricPanel(panel.RoleOwner), http.MethodGet, "/servers/1/upgrades?version=26.3", true)
	body := rec.Body.String()
	wantBody(t, body, `action="/servers/1/edit"`, `<option value="26.4">`, `<option value="26.3" selected>`, "Needs Java 25", `hx-get="/servers/1/upgrades"`)
	if strings.Contains(body, "<title>") {
		t.Error("htmx got the whole page")
	}
	rec, _ = serveAs(bobToken, fabricPanel(panel.RoleOwner), http.MethodGet, "/servers/1?upgrade=show", false)
	wantBody(t, rec.Body.String(), "<title>", `<option value="26.4" selected>`)

	p := fabricPanel(panel.RoleOwner)
	p.sourceErr = errors.New("dial tcp")
	rec, logs := serveAs(bobToken, p, http.MethodGet, "/servers/1/upgrades", true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `data-testid="versions-error"`) || !strings.Contains(logs, "dial tcp") {
		t.Errorf("source down: status %d, body %s, logs %s", rec.Code, rec.Body, logs)
	}
	if rec, _ := serveAs(bobToken, fabricPanel(panel.RoleOperator), http.MethodGet, "/servers/1/upgrades", true); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "<") {
		t.Errorf("by an operator: status %d, body %s; want a bare 403", rec.Code, rec.Body)
	}
}

func TestEditServer(t *testing.T) {
	tests := []struct {
		name string
		give url.Values
		want panel.Edit
	}{
		{name: "rename", give: url.Values{"name": {" smp "}}, want: panel.Edit{Name: new("smp")}},
		{name: "upgrade", give: url.Values{"version": {"26.4"}, "loader": {"fabric"}}, want: panel.Edit{Game: new("26.4")}},
		{name: "unstable upgrade", give: url.Values{"version": {"26.4"}, "unstable": {"yes"}}, want: panel.Edit{Game: new("26.4"), AcceptUnstable: true}},
		{
			name: "the machine's values", give: url.Values{"memory": {"4096"}, "port": {"25570"}, "java": {" java "}, "java_args": {"-Xss1M -Dx=y"}},
			want: panel.Edit{MemLimitMB: new(4096), Port: new(25570), JavaPath: new("java"), JavaArgs: &[]string{"-Xss1M", "-Dx=y"}},
		},
		{name: "no arguments", give: url.Values{"java_args": {" "}}, want: panel.Edit{JavaArgs: &[]string{}}},
		{name: "not a number", give: url.Values{"port": {"x"}}, want: panel.Edit{Port: new(-1)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel("")
			rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/edit", goodToken, tt.give, nil)
			if rec.Code != http.StatusOK {
				t.Errorf("status %d", rec.Code)
			}
			wantBody(t, rec.Body.String(), `data-testid="edit-notice"`)
			if len(p.edits) != 1 || describeEdit(p.edits[0]) != describeEdit(tt.want) {
				t.Errorf("edits = %v, want %s", p.edits, describeEdit(tt.want))
			}
		})
	}
}

// describeEdit writes out what e points to.
func describeEdit(e panel.Edit) string {
	var b strings.Builder
	show := func(name string, set bool, v func() any) {
		if set {
			fmt.Fprintf(&b, "%s=%v ", name, v())
		}
	}
	show("name", e.Name != nil, func() any { return *e.Name })
	show("game", e.Game != nil, func() any { return *e.Game })
	show("unstable", e.AcceptUnstable, func() any { return e.AcceptUnstable })
	show("java", e.JavaPath != nil, func() any { return *e.JavaPath })
	show("args", e.JavaArgs != nil, func() any { return *e.JavaArgs })
	show("port", e.Port != nil, func() any { return *e.Port })
	show("memory", e.MemLimitMB != nil, func() any { return *e.MemLimitMB })
	return b.String()
}

func TestEditServer_Refused(t *testing.T) {
	problems := &panel.ProblemsError{What: panel.ErrInvalidServer, Problems: []string{"port must be so"}}
	tests := []struct {
		name     string
		role     panel.Role // default owner
		give     url.Values
		err      error
		wantCode int
		want     []string // nothing for a bare answer
	}{
		{name: "bad values", give: url.Values{"port": {"x"}, "memory": {"9"}}, err: problems, wantCode: http.StatusBadRequest,
			want: []string{`data-testid="edit-problem">port must be so`, `name="name" value="demo"`}},
		{name: "bad name", give: url.Values{"name": {"No"}}, err: problems, wantCode: http.StatusBadRequest, want: []string{`name="name" value="No"`}},
		{name: "running", err: panel.ErrNotStopped, wantCode: http.StatusConflict, want: []string{"Stop the server first."}},
		{name: "busy", err: nodeapi.ErrBusy, wantCode: http.StatusConflict, want: []string{"busy"}},
		{name: "not newer", err: panel.ErrNotNewer, wantCode: http.StatusConflict, want: []string{"not newer"}},
		{name: "before its modpack is there", err: panel.ErrPackPending, wantCode: http.StatusConflict, want: []string{"Start the server once"}},
		{name: "own jar", err: panel.ErrOwnJar, wantCode: http.StatusConflict, want: []string{"jar of its own"}},
		{name: "taken name", err: panel.ErrNameTaken, wantCode: http.StatusConflict, want: []string{"name already taken"}},
		{name: "source down", err: fmt.Errorf("%w: dial", panel.ErrSource), wantCode: http.StatusBadGateway, want: []string{"read right now"}},
		{name: "forbidden", err: panel.ErrForbidden, wantCode: http.StatusForbidden},
		{name: "database down", err: errors.New("disk on fire"), wantCode: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel(panel.RoleOwner)
			p.editErr = tt.err
			rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/edit", bobToken, tt.give, nil)
			body := rec.Body.String()
			if rec.Code != tt.wantCode || strings.Contains(body, "fire") || strings.Contains(body, "<html") != (len(tt.want) > 0) {
				t.Errorf("status %d, body %q; want %d", rec.Code, body, tt.wantCode)
			}
			wantBody(t, body, tt.want...)
		})
	}
	p := fabricPanel("")
	p.editErr = problems
	rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/edit", goodToken, url.Values{"port": {"x"}, "memory": {"9"}, "java": {"j"}, "java_args": {"a"}}, nil)
	wantBody(t, rec.Body.String(), `max="65535" value="x"`, `max="65536" value="9"`, `name="java" value="j"`, `name="java_args" value="a"`)
}
