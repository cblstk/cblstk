package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// tabsShown are the tabs above the page and those in the unfolded server in the tree, by
// their words, with "*" before the current one.
func tabsShown(t *testing.T, doc *html.Node) (above, beside []string) {
	t.Helper()
	read := func(id string) []string {
		var list []string
		for _, nav := range byTestID(doc, id) {
			if nav.Data == "details" && !isUnfolded(nav) {
				continue
			}
			for _, a := range find(nav, func(n *html.Node) bool { return n.Data == "a" }) {
				words := spoken(a)
				if attr(a, "aria-current") == "page" {
					words = "*" + words
				}
				list = append(list, words)
			}
		}
		return list
	}
	return read("server-tabs"), read("nav-tabs")
}

// TestTabs opens every tab of a server as each kind of user: the panel's roles say
// who may, and only what a user may open is linked.
func TestTabs(t *testing.T) {
	viewer, operator, owner, admin := 0, 1, 2, 3
	tabs := []struct {
		path, name, holds string
		from              int // the weakest that may open it
	}{
		{"", "Overview", `id="server-stats"`, viewer},
		{"/console", "Console", `data-console-url="/servers/1/console"`, viewer},
		{"/files", "Files", `data-testid="files-trail"`, owner},
		{"/content", "Mods", `data-testid="content-kinds"`, owner},
		{"/backups", "Backups", `id="server-backups"`, operator},
		{"/properties", "Settings", `data-testid="server-parts"`, owner},
		{"/settings", "Settings", `data-testid="server-name"`, owner},
		{"/access", "Settings", `data-testid="access"`, owner},
		{"/delete", "Settings", `data-testid="server-delete"`, admin},
	}
	users := []struct {
		name, token string
		role        panel.Role
		tabs        []string
	}{
		{"viewer", bobToken, panel.RoleViewer, []string{"Overview", "Console"}},
		{"operator", bobToken, panel.RoleOperator, []string{"Overview", "Console", "Backups"}},
		{"owner", bobToken, panel.RoleOwner, []string{"Overview", "Console", "Files", "Mods", "Backups", "Settings"}},
		{"admin", goodToken, "", []string{"Overview", "Console", "Files", "Mods", "Backups", "Settings"}},
	}
	for level, user := range users {
		for _, tab := range tabs {
			t.Run(user.name+tab.path, func(t *testing.T) {
				p := fabricPanel(user.role)
				if level < tab.from {
					p.backupsErr = panel.ErrForbidden // as the panel answers itself
				}
				rec, _ := serveAs(user.token, p, http.MethodGet, "/servers/1"+tab.path, false)
				if level < tab.from {
					if rec.Code != http.StatusForbidden || rec.Body.String() != "forbidden\n" {
						t.Errorf("status %d, body %q; want a bare 403", rec.Code, rec.Body)
					}
					return
				}
				if rec.Code != http.StatusOK {
					t.Fatalf("status %d, want 200", rec.Code)
				}
				body := rec.Body.String()
				wantBody(t, body, tab.holds, `id="server-state"`, `<h1 data-testid="server-name">demo</h1>`)
				want := slices.Clone(user.tabs)
				want[slices.Index(want, tab.name)] = "*" + tab.name
				if above, beside := tabsShown(t, parse(t, strings.NewReader(body))); !slices.Equal(above, want) || !slices.Equal(beside, want) {
					t.Errorf("tabs %q above, %q in the navigation; want %q", above, beside, want)
				}
				if offered := strings.Contains(body, `href="/servers/1/delete"`); offered && level < admin {
					t.Error("the part that deletes the server is linked for who can't")
				}
			})
		}
	}
	for _, tab := range tabs { // bob has no role on server 9, or there is none: the same answer
		if rec, _ := serveAs(bobToken, fabricPanel(""), http.MethodGet, "/servers/9"+tab.path, false); rec.Code != http.StatusNotFound || rec.Body.String() != "404 page not found\n" {
			t.Errorf("%s without a role: status %d, body %q; want a bare 404", tab.path, rec.Code, rec.Body)
		}
	}
}

// TestTabs_AboveTheState checks that a server's name and tabs come first on each of its
// pages: on a phone the tabs are then at the same place on all of them, with the
// state below, whether that is on a console's bar or not.
func TestTabs_AboveTheState(t *testing.T) {
	for _, path := range []string{"", "/console", "/files", "/content", "/backups", "/properties"} {
		var got []string
		for _, n := range find(open(t, fabricPanel(""), "/servers/1"+path), func(n *html.Node) bool {
			return slices.Contains([]string{"server-name", "server-tabs", "server-state"}, attr(n, "data-testid"))
		}) {
			got = append(got, attr(n, "data-testid"))
		}
		if want := []string{"server-name", "server-tabs", "server-state"}; !slices.Equal(got, want) {
			t.Errorf("%q has %q, want %q", path, got, want)
		}
	}
}

// TestTabs_PagesBelow checks the tab of the pages that have none of their own, and
// that a page about no server shows none.
func TestTabs_PagesBelow(t *testing.T) {
	for path, want := range map[string]string{
		"/servers/1/files/edit?path=a.txt": "*Files", "/servers/1/files/item?path=a.txt": "*Files",
		"/servers/1/content/updates": "*Mods", "/servers/1/modpack": "*Mods", "/account": "", "/servers/new": "",
	} {
		p := wholePanel()
		p.servers[0].Pack = "oldpack1"
		above, beside := tabsShown(t, open(t, p, path))
		if want == "" && (len(above) > 0 || len(beside) > 0) || want != "" && (!slices.Contains(above, want) || !slices.Contains(beside, want)) {
			t.Errorf("%s: tabs %q above, %q in the navigation; want %q", path, above, beside, want)
		}
	}
}

// TestTabs_Content checks that the tab is called what the server mainly takes, and
// that one with a jar of its own has none.
func TestTabs_Content(t *testing.T) {
	for loader, want := range map[loaders.Loader]string{loaders.Fabric: "Mods", loaders.Paper: "Plugins", loaders.Vanilla: "Data packs", "": ""} {
		p := fabricPanel(panel.RoleOwner)
		p.servers[0].Software.Loader = loader
		tabs, _ := tabsShown(t, open(t, p, "/servers/1"))
		if want == "" && len(tabs) != 5 || want != "" && !slices.Contains(tabs, want) {
			t.Errorf("%q: tabs %q, want %q", loader, tabs, want)
		}
	}
}

// TestOldAddresses checks the addresses that were something else before a server's
// page had tabs.
func TestOldAddresses(t *testing.T) {
	rec, _ := serve(fabricPanel(""), http.MethodGet, "/servers/1?upgrade=show", false)
	if at := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || at != "/servers/1/settings?upgrade=show" {
		t.Errorf("the open upgrade: status %d to %q; want it on its tab", rec.Code, at)
	}
	for _, htmx := range []bool{true, false} {
		rec, _ := serve(demoPanel(), http.MethodGet, "/servers/1/backups", htmx)
		if page := strings.Contains(rec.Body.String(), "<html"); rec.Code != http.StatusOK || page == htmx || rec.Header().Get("Vary") != "HX-Request" {
			t.Errorf("backups with htmx %t: status %d, a whole page %t, Vary %q", htmx, rec.Code, page, rec.Header().Get("Vary"))
		}
	}
}

// TestFormsAnswerWithTheirTab sends every form that is answered with a page of the
// server, once done and once refused where the page says why.
func TestFormsAnswerWithTheirTab(t *testing.T) {
	refusal := &panel.ProblemsError{What: panel.ErrInvalidServer, Problems: []string{"no"}}
	const backup = "20261215T103000Z-manual"
	for _, tt := range []struct {
		name, path string
		form       url.Values
		break_     func(*fakePanel)
		want       string // on the page
		tab        string
	}{
		{name: "back up", path: "backups", want: `data-testid="backup-now"`, tab: "Backups"},
		{name: "back up, refused", path: "backups", break_: func(p *fakePanel) { p.backupErr = nodeapi.ErrBusy }, want: `data-testid="backup-error"`, tab: "Backups"},
		{name: "restore", path: "backups/" + backup + "/restore", want: `data-testid="restore-confirm"`, tab: "Backups"},
		{name: "delete a copy", path: "copies/" + backup + "/delete", want: `data-testid="backup-notice"`, tab: "Backups"},
		{name: "copying", path: "offsite", form: url.Values{"on": {"true"}}, want: `data-testid="copying-notice"`, tab: "Backups"},
		{name: "schedule", path: "settings", form: url.Values{"backup_every_h": {"6"}, "backup_keep": {"3"}}, want: `data-testid="schedule-notice"`, tab: "Backups"},
		{name: "schedule, refused", path: "settings", form: url.Values{"backup_every_h": {"x"}}, want: `data-testid="schedule-problem"`, tab: "Backups"},
		{name: "sleep", path: "settings", form: url.Values{"sleep_after_min": {"6"}}, want: `data-testid="sleep-notice"`, tab: "Settings"},
		{name: "sleep, refused", path: "settings", form: url.Values{"sleep_after_min": {"x"}}, want: `data-testid="sleep-problem"`, tab: "Settings"},
		{name: "rename", path: "edit", form: url.Values{"name": {"x"}}, want: `data-testid="name-notice"`, tab: "Settings"},
		{name: "rename, refused", path: "edit", form: url.Values{"name": {"X"}}, break_: func(p *fakePanel) { p.editErr = refusal }, want: `data-testid="name-problem"`, tab: "Settings"},
		{name: "install", path: "install", want: `id="server-install"`, tab: "Settings"},
		{name: "grant", path: "access/grant", form: url.Values{"username": {"dave"}, "role": {"viewer"}}, want: `data-testid="grant-notice"`, tab: "Settings"},
		{name: "delete, refused", path: "delete", break_: func(p *fakePanel) { p.deleteErr = panel.ErrNotConfirmed }, want: `data-testid="delete-error"`, tab: "Settings"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel("")
			p.offsite = offsitePanel().offsite
			p.copies.On = true
			p.servers[0].Settings.BackupKeep = 1 // the fewest, as every server has
			if tt.break_ != nil {
				tt.break_(p)
			}
			rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/"+tt.path, goodToken, tt.form, nil)
			body := rec.Body.String()
			wantBody(t, body, tt.want)
			if above, _ := tabsShown(t, parse(t, strings.NewReader(body))); !slices.Contains(above, "*"+tt.tab) {
				t.Errorf("status %d with the tabs %q, want %s", rec.Code, above, tt.tab)
			}
		})
	}
}

// TestSettingsLeaveTheRestAlone checks that a form that has some of the settings
// leaves the others as they are stored.
func TestSettingsLeaveTheRestAlone(t *testing.T) {
	stored := panel.ServerSettings{SleepAfterMin: 15, BackupEveryH: 24, BackupKeep: 9}
	for _, tt := range []struct {
		name string
		form url.Values
		want panel.ServerSettings
	}{
		{"sleep", url.Values{"sleep_after_min": {"5"}}, panel.ServerSettings{SleepAfterMin: 5, BackupEveryH: 24, BackupKeep: 9}},
		{"schedule", url.Values{"backup_every_h": {"6"}, "backup_keep": {"3"}}, panel.ServerSettings{SleepAfterMin: 15, BackupEveryH: 6, BackupKeep: 3}},
		{"all, as before the tabs", url.Values{"sleep_after_min": {"0"}, "backup_every_h": {"0"}, "backup_keep": {"1"}}, panel.ServerSettings{BackupKeep: 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.servers[0].Settings = stored
			rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/settings", goodToken, tt.form, nil)
			if rec.Code != http.StatusOK || !slices.Equal(p.settings, []panel.ServerSettings{tt.want}) {
				t.Errorf("status %d, stored %v; want %v", rec.Code, p.settings, tt.want)
			}
		})
	}
}

// TestHead checks what is above every tab: players and memory while the server has
// a process and they are known, and buttons that keep the keyboard's focus when the
// head is replaced: that takes an id, and a button that is not disabled.
func TestHead(t *testing.T) {
	for _, tt := range []struct {
		name  string
		state nodeapi.State
		err   error
		want  bool
	}{
		{name: "running", state: nodeapi.StateRunning, want: true},
		{name: "stopped", state: nodeapi.StateStopped},
		{name: "no stats", state: nodeapi.StateRunning, err: fmt.Errorf("/sys/secret: denied")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.stats, p.statsErr, p.servers[0].State = runningStats(), tt.err, tt.state
			for _, path := range []string{"/servers/1/state", "/servers/1/console"} {
				rec, _ := serve(p, http.MethodGet, path, false)
				doc := parse(t, rec.Body)
				players, memory := byTestID(doc, "head-players"), byTestID(doc, "head-memory")
				if rec.Code != http.StatusOK || (len(players) == 1) != tt.want || (len(memory) == 1) != tt.want {
					t.Fatalf("%s: status %d, players shown %d times and memory %d", path, rec.Code, len(players), len(memory))
				}
				if tt.want && !strings.Contains(spoken(players[0]), "3 / 20") {
					t.Errorf("%s: %q, want 3 of 20 players", path, spoken(players[0]))
				}
				for _, id := range []string{"start", "stop"} {
					b := byTestID(doc, id)[0]
					off := attr(b, "aria-disabled") == "true"
					if attr(b, "id") != "server-"+id || off != (attr(b, "type") == "button") || slices.ContainsFunc(b.Attr, func(a html.Attribute) bool { return a.Key == "disabled" }) {
						t.Errorf("%s: %s is %v", path, id, b.Attr)
					}
				}
			}
		})
	}
}
