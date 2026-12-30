package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// TestOverview_Console checks that everyone who sees the server has its console on
// the first page, and that only who may send commands has the line for them.
func TestOverview_Console(t *testing.T) {
	for role, commands := range map[panel.Role]int{panel.RoleViewer: 0, panel.RoleOperator: 1, panel.RoleOwner: 1} {
		p := fabricPanel(role)
		rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1", false)
		body := rec.Body.String()
		wantBody(t, body, `data-console-url="/servers/1/console"`, `<script src="/static/js/console.js" defer></script>`)
		if got := len(byTestID(parse(t, strings.NewReader(body)), "console-form")); got != commands {
			t.Errorf("%s: %d lines for commands, want %d", role, got, commands)
		}
	}
}

// TestConsoleBar checks that the state with its buttons is once on every page of a
// server: on top of the console where there is one, beside the name or below the tabs elsewhere.
func TestConsoleBar(t *testing.T) {
	for path, place := range map[string]string{"": "console-bar", "/console": "console-bar", "/backups": "server-head", "/settings": "server-head"} {
		for role, buttons := range map[panel.Role]int{panel.RoleViewer: 0, panel.RoleOwner: 1} {
			if role == panel.RoleViewer && place != "console-bar" {
				continue // not a viewer's page
			}
			rec, _ := serveAs(bobToken, fabricPanel(role), http.MethodGet, "/servers/1"+path, false)
			doc := parse(t, rec.Body)
			holders := byTestID(doc, place)
			if len(holders) != 1 || len(byTestID(doc, "server-state")) != 1 || len(byTestID(holders[0], "server-state")) != 1 {
				t.Fatalf("%q as %s: status %d, %d times %s, %d states; want one state in it", path, role, rec.Code, len(holders), place, len(byTestID(doc, "server-state")))
			}
			for _, name := range []string{"start", "stop"} {
				if got := len(byTestID(holders[0], name)); got != buttons {
					t.Errorf("%q as %s: %d buttons to %s, want %d", path, role, got, name, buttons)
				}
			}
		}
	}
}

// TestState_Active checks that the state block says if the server has a process: the
// console says "Not running." by it instead of trying to connect for ever.
func TestState_Active(t *testing.T) {
	for state, want := range map[nodeapi.State]string{
		nodeapi.StateStopped: "false", nodeapi.StateCrashed: "false", nodeapi.StateSleeping: "false",
		nodeapi.StateStarting: "true", nodeapi.StateRunning: "true", nodeapi.StateStopping: "true",
	} {
		p := fabricPanel(panel.RoleViewer)
		p.servers[0].State = state
		for _, path := range []string{"/servers/1/console", "/servers/1/state"} { // as it comes, and as it is asked for again
			rec, _ := serveAs(bobToken, p, http.MethodGet, path, false)
			blocks := byTestID(parse(t, rec.Body), "server-state")
			if len(blocks) != 1 || attr(blocks[0], "data-active") != want {
				t.Errorf("%s, %s: %d state blocks, want one with data-active %s", path, state, len(blocks), want)
			}
		}
	}
}

// installs are what a node can say of a server's installs.
var (
	installing    = nodeapi.Backups{Task: nodeapi.TaskInstall}
	installFailed = nodeapi.Backups{Last: nodeapi.LastTask{Task: nodeapi.TaskInstall, At: time.Date(2026, 12, 22, 9, 5, 0, 0, time.UTC), Failed: true}}
)

// TestOverview_Install checks that an owner sees an install that runs or failed on
// the first page, and nothing of one that went well.
func TestOverview_Install(t *testing.T) {
	for _, tt := range []struct {
		name   string
		role   panel.Role
		give   nodeapi.Backups
		ownJar bool
		want   string // the test id of what is said, "" for nothing
		absent bool   // the block isn't there at all
	}{
		{name: "running", role: panel.RoleOwner, give: installing, want: "install-task"},
		{name: "failed", role: panel.RoleOwner, give: installFailed, want: "install-failed"},
		{name: "went well", role: panel.RoleOwner},
		{name: "an operator", role: panel.RoleOperator, give: installFailed, absent: true},
		{name: "a jar of its own", role: panel.RoleOwner, ownJar: true, absent: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel(tt.role)
			p.backups = tt.give
			if tt.ownJar {
				p.servers[0].Software = loaders.Pinned{}
			}
			addresses := []string{"/servers/1", "/servers/1/install?on=overview"} // as it comes, and as it is asked for again
			if tt.absent {
				addresses = addresses[:1]
			}
			for _, address := range addresses {
				rec, _ := serveAs(bobToken, p, http.MethodGet, address, address != "/servers/1")
				doc := parse(t, rec.Body)
				blocks := byTestID(doc, "install")
				if (len(blocks) == 0) != tt.absent {
					t.Fatalf("%s: %d install blocks", address, len(blocks))
				}
				if tt.absent {
					continue
				}
				if said := spoken(blocks[0]); (said != "") != (tt.want != "") || (tt.want != "" && len(byTestID(doc, tt.want)) != 1) {
					t.Errorf("%s: says %q, want %q", address, said, tt.want)
				}
				if get := attr(blocks[0], "hx-get"); get != "/servers/1/install?on=overview" {
					t.Errorf("%s: asks %s next, which has the button of the settings", address, get)
				}
			}
		})
	}
}

// TestOverview_Retry checks that installing again from the first page is answered
// there, with and without htmx, also when it is refused.
func TestOverview_Retry(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want string
		code int
	}{
		{name: "started", want: "install-failed", code: http.StatusOK}, // the fake node still says so
		{name: "refused", err: panel.ErrNotStopped, want: "install-error", code: http.StatusConflict},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel(panel.RoleOwner)
			p.backups, p.editErr = installFailed, tt.err
			rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/install?on=overview", bobToken, url.Values{}, nil)
			doc := parse(t, rec.Body)
			above, _ := tabsShown(t, doc)
			if rec.Code != tt.code || len(above) == 0 || above[0] != "*Overview" || len(byTestID(doc, tt.want)) != 1 {
				t.Errorf("status %d with the tabs %q and %d times %s", rec.Code, above, len(byTestID(doc, tt.want)), tt.want)
			}
			rec, _ = request(panelHandler(p), http.MethodPost, "/servers/1/install?on=overview", bobToken, url.Values{}, http.Header{"Hx-Request": {"true"}})
			if doc := parse(t, rec.Body); rec.Code != http.StatusOK || len(byTestID(doc, tt.want)) != 1 || len(byTestID(doc, "nav-server")) != 0 {
				t.Errorf("htmx: status %d, %d times %s; want only the block", rec.Code, len(byTestID(doc, tt.want)), tt.want)
			}
		})
	}
}
