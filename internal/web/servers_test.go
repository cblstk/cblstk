package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/internal/release"
	"git.h0stb3rry.org/cblstk/cblstk/internal/version"
	"git.h0stb3rry.org/cblstk/cblstk/web/static"
)

// fakePanel serves fixed servers and records actions and who asked. It
// decides nothing: tests set the panel's answers.
type fakePanel struct {
	servers  []panel.Server
	lists    int         // how often Servers was asked
	listErr  error       // returned by Servers and Server when set
	actErr   error       // returned by Start and Stop when set
	gone     atomic.Bool // Server finds no server, as after a revoke
	started  []int64
	stopped  []int64
	stats    panel.ServerStats
	statsErr error // returned by Stats when set

	backups    nodeapi.Backups
	backupsErr error     // returned by Backups when set
	backupErr  error     // returned by the backup actions when set
	backupBody io.Reader // what OpenBackup reads, when set
	tasks      []string  // the backup actions, as "restore 1 <name>"

	// in offsite_test.go and copies_test.go
	offsite    *panel.OffsiteTarget // what Offsite returns; nil for ErrNoOffsite
	keyLine    string               // of the machine that is found, "" if a password logs in
	offsiteErr error                // returned by the changes of the storage and the older copies when set
	older      []panel.Copy         // what OlderCopies returns
	olderErr   error                // returned by OlderCopies when set
	copies     panel.Copies         // what Copies returns
	copiesErr  error                // returned by Copies when set

	settings    []panel.ServerSettings // what SetSettings was asked to store
	settingsErr error                  // returned by SetSettings when set

	created       []panel.CreateServer // what Create was asked for
	createErr     error                // returned by Create when set
	createdAnyway bool                 // Create returns a server with its error
	sourceErr     error                // returned by Versions, Upgrades and Java when set
	javaErr       error                // returned by Java alone when set
	channel       loaders.Channel      // what Channel returns; "" for stable
	channelErr    error                // returned by Channel when set

	edits   []panel.Edit // what Edit was asked for; RetryInstall adds an empty one
	editErr error        // returned by both when set

	deleted   []string // what Delete was asked for, as "<id> <confirm>"
	deleteErr error    // returned by Delete when set

	about      panel.About // what AboutContent, ContentHistory and ContentImage return
	aboutErr   error
	history    []modrinth.Version
	historyErr error
	image      modrinth.Picture
	imageErr   error

	// in files_test.go
	files    nodeapi.FileList // what Files returns
	filesErr error            // returned by Files when set
	listed   []string         // the folders Files was asked for
	fileErr  error            // returned by the other file methods when set
	failOn   string           // the name Upload refuses
	content  string           // what Download sends
	cut      int              // how many bytes Download leaves out
	text     panel.Text       // what OpenText returns

	// in properties_test.go
	properties panel.Properties // what Properties returns
	setErr     error            // returned by SetProperties when set

	// in content_test.go
	contents  panel.ContentList  // what Content returns
	found     panel.ContentFound // what FindContent returns
	findErr   error              // returned by FindContent when set
	offer     panel.Offer        // what OfferContent returns
	pack      panel.ResourcePack // what ResourcePack returns
	check     panel.UpgradeCheck // what CheckUpgrade returns
	updates   []panel.Change
	packOffer panel.PackOffer // what OfferPack returns
	packErr   error           // returned by OfferPack when set
	changeErr error           // returned by the changes to content when set

	modpack    panel.ServerModpack // what ModpackOf returns
	modpackErr error
	packUpdate panel.PackUpdateOffer // what OfferPackUpdate returns
	updateErr  error

	newRelease  panel.NewRelease // what NewRelease returns to an admin, when set
	checks      bool             // the check for releases is on
	neverChecks bool             // this build has none
	checkSet    []bool           // what SetReleaseCheck was asked for
	checkSetErr error            // returned by it when set

	targets    []panel.AlertTarget // what AlertTargets returns
	targetsErr error
	browsers   []panel.AlertBrowser
	alertErr   error // returned by the changes to where alerts go when set

	mu     sync.Mutex
	actors []panel.Actor // who asked, every call
}

func (f *fakePanel) saw(by panel.Actor) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, by)
}

// askedBy reports whether every call so far came from by, and there was one.
func (f *fakePanel) askedBy(by panel.Actor) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.actors {
		if a != by {
			return false
		}
	}
	return len(f.actors) > 0
}

func (f *fakePanel) Servers(_ context.Context, by panel.Actor) ([]panel.Server, error) {
	f.saw(by)
	f.mu.Lock()
	f.lists++
	f.mu.Unlock()
	return f.servers, f.listErr
}

func (f *fakePanel) NewRelease(by panel.Actor) (panel.NewRelease, bool) {
	f.saw(by)
	return f.newRelease, by.Admin && f.newRelease != panel.NewRelease{}
}

func (f *fakePanel) ChecksReleases(by panel.Actor) (on, ok bool) {
	f.saw(by)
	return f.checks, by.Admin && !f.neverChecks
}

func (f *fakePanel) SetReleaseCheck(_ context.Context, by panel.Actor, on bool) error {
	f.saw(by)
	if !by.Admin {
		return panel.ErrForbidden
	}
	f.checkSet = append(f.checkSet, on)
	return f.checkSetErr
}

func (f *fakePanel) Server(_ context.Context, by panel.Actor, id int64) (panel.Server, error) {
	f.saw(by)
	if f.gone.Load() {
		return panel.Server{}, fmt.Errorf("server %d: %w", id, panel.ErrNotFound)
	}
	if f.listErr != nil {
		return panel.Server{}, f.listErr
	}
	for _, s := range f.servers {
		if s.ID == id {
			return s, nil
		}
	}
	return panel.Server{}, fmt.Errorf("server %d: %w", id, panel.ErrNotFound)
}

func (f *fakePanel) Start(ctx context.Context, by panel.Actor, id int64) error {
	if _, err := f.Server(ctx, by, id); err != nil {
		return err
	}
	f.started = append(f.started, id)
	return f.actErr
}

func (f *fakePanel) Stop(ctx context.Context, by panel.Actor, id int64) error {
	if _, err := f.Server(ctx, by, id); err != nil {
		return err
	}
	f.stopped = append(f.stopped, id)
	return f.actErr
}

func demoPanel() *fakePanel {
	return &fakePanel{servers: []panel.Server{
		{ID: 1, Name: "demo", Dir: "/data/servers/demo", Port: 25565, MemLimitMB: 2048, State: nodeapi.StateRunning},
		{ID: 2, Name: "smp", Dir: "/data/servers/smp", Port: 25566, MemLimitMB: 4096, State: nodeapi.StateCrashed},
	}}
}

// serve sends a request as the panel's own page would, logged in as alice,
// an admin, and returns the response and what was logged.
func serve(p Panel, method, path string, htmx bool) (*httptest.ResponseRecorder, string) {
	return serveAs(goodToken, p, method, path, htmx)
}

// serveAs is serve for the session token.
func serveAs(token string, p Panel, method, path string, htmx bool) (*httptest.ResponseRecorder, string) {
	var logs bytes.Buffer
	h := NewHandler(Site{Port: "8080"}, p, &fakeAccounts{}, slog.New(slog.NewTextHandler(&logs, nil)))
	req := httptest.NewRequest(method, path, nil)
	req.Host = "localhost:8080"
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec, logs.String()
}

func wantBody(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("body does not contain %q", w)
		}
	}
}

func TestServerList_NewRelease(t *testing.T) {
	latest, err := release.Parse("v0.7.4")
	if err != nil {
		t.Fatal(err)
	}
	running, err := release.Parse("v0.7.3")
	if err != nil {
		t.Fatal(err)
	}
	linkOnly := panel.NewRelease{Latest: latest, Running: running}
	withCommands := linkOnly
	withCommands.Commands = "curl one\nsudo sh update.sh v0.7.4"
	const (
		notice   = `data-testid="new-release"`
		commands = `data-testid="update-commands"`
	)
	tests := []struct {
		name       string
		token      string
		newRelease panel.NewRelease
		want, not  []string
	}{
		{name: "none", token: goodToken, not: []string{notice, commands}},
		{
			name: "a system install", token: goodToken, newRelease: withCommands,
			want: []string{
				notice, "cblstk v0.7.4 is out. This is v0.7.3.", `href="https://github.com/cblstk/cblstk/releases/tag/v0.7.4"`,
				commands, "curl one\nsudo sh update.sh v0.7.4",
			},
		},
		{name: "another install", token: goodToken, newRelease: linkOnly, want: []string{notice, "/releases/tag/v0.7.4"}, not: []string{commands}},
		{name: "no admin", token: bobToken, newRelease: withCommands, not: []string{notice, commands, "v0.7.4"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.newRelease = tt.newRelease
			rec, _ := serveAs(tt.token, p, http.MethodGet, "/", false)
			body := rec.Body.String()
			wantBody(t, body, append(tt.want, `data-testid="server-list"`)...)
			for _, not := range tt.not {
				if strings.Contains(body, not) {
					t.Errorf("body contains %q", not)
				}
			}
			if at := strings.Index(body, notice); at > strings.Index(body, `data-testid="server-list"`) {
				t.Error("the notice is below the servers")
			}
		})
	}
}

func TestServerList_Source(t *testing.T) {
	const source = `<a href="https://git.h0stb3rry.org/cblstk/cblstk" target="_blank" rel="noopener noreferrer">Source code</a>`
	running := "cblstk " + version.Get().Version
	tests := []struct {
		name        string
		token       string
		wantVersion bool
	}{
		{name: "admin", token: goodToken, wantVersion: true},
		{name: "no admin", token: bobToken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, _ := serveAs(tt.token, demoPanel(), http.MethodGet, "/", false)
			body := rec.Body.String()
			wantBody(t, body, source)
			if got := strings.Contains(body, running); got != tt.wantVersion {
				t.Errorf("body contains %q: %v, want %v", running, got, tt.wantVersion)
			}
		})
	}
}

func TestServerList_ReleaseCheck(t *testing.T) {
	const form = `action="/release-check"`
	tests := []struct {
		name      string
		token     string
		panel     *fakePanel
		want, not string
	}{
		{name: "on", token: goodToken, panel: &fakePanel{checks: true}, want: `name="on" value="false"`, not: `value="true"`},
		{name: "off", token: goodToken, panel: &fakePanel{}, want: `name="on" value="true"`, not: `value="false"`},
		{name: "a build that never asks", token: goodToken, panel: &fakePanel{checks: true, neverChecks: true}, not: form},
		{name: "no admin", token: bobToken, panel: &fakePanel{checks: true}, not: form},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, _ := serveAs(tt.token, tt.panel, http.MethodGet, "/", false)
			body := rec.Body.String()
			if tt.want != "" {
				wantBody(t, body, form, tt.want)
			}
			if strings.Contains(body, tt.not) {
				t.Errorf("body contains %q", tt.not)
			}
		})
	}
}

func TestSetReleaseCheck(t *testing.T) {
	tests := []struct {
		name     string
		token    string
		on       string
		err      error
		wantCode int
		want     []bool
	}{
		{name: "on", token: goodToken, on: "true", wantCode: http.StatusSeeOther, want: []bool{true}},
		{name: "off", token: goodToken, on: "false", wantCode: http.StatusSeeOther, want: []bool{false}},
		{name: "neither", token: goodToken, on: "maybe", wantCode: http.StatusBadRequest},
		{name: "nothing", token: goodToken, wantCode: http.StatusBadRequest},
		{name: "no admin", token: bobToken, on: "false", wantCode: http.StatusForbidden},
		{name: "not stored", token: goodToken, on: "false", err: errors.New("/var/lib is full"), wantCode: http.StatusInternalServerError, want: []bool{false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &fakePanel{checkSetErr: tt.err}
			h := func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, &fakeAccounts{}, log) }
			rec, _ := request(h, http.MethodPost, "/release-check", tt.token, url.Values{"on": {tt.on}}, nil)
			if rec.Code != tt.wantCode || !slices.Equal(p.checkSet, tt.want) {
				t.Errorf("status %d, set %v; want %d, %v", rec.Code, p.checkSet, tt.wantCode, tt.want)
			}
			if at := rec.Header().Get("Location"); tt.wantCode == http.StatusSeeOther && at != "/" {
				t.Errorf("sent to %q, want the start page", at)
			}
			if strings.Contains(rec.Body.String(), "/var/lib") {
				t.Error("the page says why it failed; that is for the log")
			}
		})
	}
	p := &fakePanel{checks: true}
	h := func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, &fakeAccounts{}, log) }
	if rec, _ := request(h, http.MethodPost, "/release-check", "", url.Values{"on": {"false"}}, nil); rec.Code != http.StatusSeeOther || len(p.checkSet) != 0 {
		t.Errorf("without a session: status %d, set %v; want the login page", rec.Code, p.checkSet)
	}
}

// TestServerPage_Software checks that the page says what the server runs, unless
// that is a jar of its own.
func TestServerPage_Software(t *testing.T) {
	rec, _ := serve(fabricPanel(""), http.MethodGet, "/servers/1", false)
	wantBody(t, rec.Body.String(), `data-testid="software-label">Fabric 26.3 (build 0.19.5+1.1.1)`)
	rec, _ = serve(demoPanel(), http.MethodGet, "/servers/1", false)
	if strings.Contains(rec.Body.String(), "software-label") {
		t.Error("software is shown for a jar of the server's own")
	}
}

func TestServerPage(t *testing.T) {
	rec, _ := serve(demoPanel(), http.MethodGet, "/servers/1", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	wantBody(t, rec.Body.String(),
		"<title>demo - Cobblestack</title>",
		`<h1 data-testid="server-name">demo</h1>`,
		"/data/servers/demo", "2048 MB", `id="server-stats"`,
		`hx-get="/servers/1/state?shown=running" hx-trigger="every 2s"`,
		`action="/servers/1/start" hx-post="/servers/1/start"`,
	)
	wantButtons(t, rec.Body.String(), "Start (off)", "Stop")
}

// TestPagesAskAsTheSessionsUser checks that every page asks the panel as
// the logged-in user, so the panel's checks apply to them.
func TestPagesAskAsTheSessionsUser(t *testing.T) {
	for _, tt := range []struct{ method, path string }{
		{method: http.MethodGet, path: "/"},
		{method: http.MethodGet, path: "/servers/1"},
		{method: http.MethodGet, path: "/servers/1/state"},
		{method: http.MethodPost, path: "/servers/1/start"},
		{method: http.MethodPost, path: "/servers/1/stop"},
	} {
		p := demoPanel()
		serveAs(bobToken, p, tt.method, tt.path, true)
		if !p.askedBy(panel.Session{User: bob}.Actor()) {
			t.Errorf("%s %s asked as %v, want bob", tt.method, tt.path, p.actors)
		}
	}
}

// TestServerPage_ByRole checks what each kind of user is offered. Hiding
// is only a courtesy: the panel refuses what they may not do.
func TestServerPage_ByRole(t *testing.T) {
	tests := []struct {
		name        string
		giveToken   string
		giveRole    panel.Role
		wantButtons bool
		wantDir     bool
		wantInput   bool
	}{
		{name: "admin", giveToken: goodToken, giveRole: "", wantButtons: true, wantDir: true, wantInput: true},
		{name: "owner", giveToken: bobToken, giveRole: panel.RoleOwner, wantButtons: true, wantDir: false, wantInput: true},
		{name: "operator", giveToken: bobToken, giveRole: panel.RoleOperator, wantButtons: true, wantDir: false, wantInput: true},
		{name: "viewer", giveToken: bobToken, giveRole: panel.RoleViewer, wantButtons: false, wantDir: false, wantInput: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.servers[0].Role = tt.giveRole
			for _, path := range []string{"/servers/1", "/servers/1/state"} {
				rec, _ := serveAs(tt.giveToken, p, http.MethodGet, path, false)
				body := rec.Body.String()
				if got := strings.Contains(body, `data-testid="start"`) && strings.Contains(body, `data-testid="stop"`); got != tt.wantButtons {
					t.Errorf("%s: start and stop shown = %v, want %v", path, got, tt.wantButtons)
				}
				if strings.Contains(body, `data-testid="start"`) != strings.Contains(body, `data-testid="stop"`) {
					t.Errorf("%s: only one of start and stop shown", path)
				}
			}
			rec, _ := serveAs(tt.giveToken, p, http.MethodGet, "/servers/1", false)
			if got := strings.Contains(rec.Body.String(), "/data/servers/demo"); got != tt.wantDir {
				t.Errorf("directory shown = %v, want %v", got, tt.wantDir)
			}
			rec, _ = serveAs(tt.giveToken, p, http.MethodGet, "/servers/1/console", false)
			body := rec.Body.String()
			if got := strings.Contains(body, "data-console-input"); got != tt.wantInput {
				t.Errorf("command input shown = %v, want %v", got, tt.wantInput)
			}
		})
	}
}

func TestServerNotFound(t *testing.T) {
	for _, path := range []string{"/servers/9", "/servers/0", "/servers/-1", "/servers/abc", "/servers/9/state"} {
		rec, logs := serve(demoPanel(), http.MethodGet, path, false)
		if rec.Code != http.StatusNotFound || rec.Body.String() != "404 page not found\n" || logs != "" {
			t.Errorf("GET %s: status %d, body %q, logs %q; want a bare 404", path, rec.Code, rec.Body, logs)
		}
	}
	for _, path := range []string{"/servers/9/start", "/servers/abc/stop"} {
		if rec, _ := serve(demoPanel(), http.MethodPost, path, true); rec.Code != http.StatusNotFound {
			t.Errorf("POST %s: status %d, want 404", path, rec.Code)
		}
	}
}

// TestStatePollTellsThePageOfANewState: the state block's poll names the
// state the page shows, and the answer fires server-state when the server
// is in another, so the rest of the page (its backups) catches up.
func TestStatePollTellsThePageOfANewState(t *testing.T) {
	tests := []struct {
		name, path  string
		wantTrigger string
	}{
		{name: "same state", path: "/servers/2/state?shown=crashed", wantTrigger: ""},
		{name: "it stopped", path: "/servers/1/state?shown=stopping", wantTrigger: "server-state"},
		{name: "page names no state", path: "/servers/2/state", wantTrigger: "server-state"},
		{name: "page names a bogus one", path: "/servers/2/state?shown=%3Cx%3E", wantTrigger: "server-state"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, _ := serve(demoPanel(), http.MethodGet, tt.path, true)
			if got := rec.Header().Get("HX-Trigger"); got != tt.wantTrigger {
				t.Errorf("HX-Trigger = %q, want %q", got, tt.wantTrigger)
			}
		})
	}
	rec, _ := serve(demoPanel(), http.MethodGet, "/servers/2/state?shown=running", true)
	wantBody(t, rec.Body.String(), `hx-get="/servers/2/state?shown=crashed"`)
}

func TestStateFragment(t *testing.T) {
	rec, _ := serve(demoPanel(), http.MethodGet, "/servers/2/state", true)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "<html") {
		t.Fatalf("status %d, body %q; want only the fragment", rec.Code, body)
	}
	wantBody(t, body, `id="server-state"`)
	wantButtons(t, body, "Start", "Stop (off)")
}

func TestActions(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		htmx      bool
		actErr    error
		wantCode  int
		wantStart []int64
		wantStop  []int64
		wantBody  []string
		wantLog   string
	}{
		{name: "start with htmx", path: "/servers/2/start", htmx: true, wantCode: http.StatusOK, wantStart: []int64{2}, wantBody: []string{`id="server-state"`}},
		{name: "stop with htmx", path: "/servers/1/stop", htmx: true, wantCode: http.StatusOK, wantStop: []int64{1}, wantBody: []string{`id="server-state"`}},
		{name: "start without JavaScript", path: "/servers/2/start", wantCode: http.StatusSeeOther, wantStart: []int64{2}},
		{
			name: "failed start shows why", path: "/servers/1/start", htmx: true,
			actErr:   fmt.Errorf("start server 1: %w", nodeapi.ErrInvalidTransition),
			wantCode: http.StatusOK, wantStart: []int64{1},
			wantBody: []string{`data-testid="action-error">Could not start: start server 1: invalid state transition</p>`},
			wantLog:  "invalid state transition",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.actErr = tt.actErr
			rec, logs := serve(p, http.MethodPost, tt.path, tt.htmx)
			if rec.Code != tt.wantCode {
				t.Fatalf("status %d, want %d", rec.Code, tt.wantCode)
			}
			if fmt.Sprint(p.started) != fmt.Sprint(tt.wantStart) || fmt.Sprint(p.stopped) != fmt.Sprint(tt.wantStop) {
				t.Errorf("started %v stopped %v; want %v and %v", p.started, p.stopped, tt.wantStart, tt.wantStop)
			}
			if tt.wantCode == http.StatusSeeOther {
				if loc := rec.Header().Get("Location"); loc != "/servers/2" {
					t.Errorf("Location = %q, want /servers/2", loc)
				}
			}
			wantBody(t, rec.Body.String(), tt.wantBody...)
			if got, want := rec.Header().Get("HX-Trigger"), map[bool]string{true: "server-state"}[tt.htmx]; got != want {
				t.Errorf("HX-Trigger = %q, want %q", got, want)
			}
			if !strings.Contains(logs, tt.wantLog) {
				t.Errorf("logs %q, want %q", logs, tt.wantLog)
			}
		})
	}
}

// TestActions_Refused checks the answers to an action the panel refused,
// and that a user who is not an admin never sees the cause of a failure.
func TestActions_Refused(t *testing.T) {
	tests := []struct {
		name      string
		giveToken string
		giveErr   error
		wantCode  int
		wantBody  string
	}{
		{name: "too weak a role", giveToken: bobToken, giveErr: fmt.Errorf("server 1: %w", panel.ErrForbidden), wantCode: http.StatusForbidden, wantBody: "forbidden"},
		{name: "no role", giveToken: bobToken, giveErr: fmt.Errorf("server 1: %w", panel.ErrNotFound), wantCode: http.StatusNotFound, wantBody: "not found"},
		{
			name: "wrong state", giveToken: bobToken, giveErr: fmt.Errorf("start server 1: %w", nodeapi.ErrInvalidTransition),
			wantCode: http.StatusOK, wantBody: `data-testid="action-error">Could not start: not possible in its current state.</p>`,
		},
		{
			name: "other failure", giveToken: bobToken, giveErr: errors.New("exec /secret/java: no such file"),
			wantCode: http.StatusOK, wantBody: `data-testid="action-error">Could not start: internal error.</p>`,
		},
		{
			name: "other failure for an admin", giveToken: goodToken, giveErr: errors.New("exec /secret/java: no such file"),
			wantCode: http.StatusOK, wantBody: `data-testid="action-error">Could not start: exec /secret/java: no such file</p>`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.actErr = tt.giveErr
			rec, logs := serveAs(tt.giveToken, p, http.MethodPost, "/servers/1/start", true)
			if rec.Code != tt.wantCode {
				t.Fatalf("status %d, want %d", rec.Code, tt.wantCode)
			}
			body := rec.Body.String()
			if !strings.Contains(body, tt.wantBody) {
				t.Errorf("body %q, want %q", body, tt.wantBody)
			}
			if tt.giveToken == bobToken && strings.Contains(body, "/secret") {
				t.Errorf("body %q shows the cause", body)
			}
			if tt.wantCode != http.StatusOK && (body != tt.wantBody+"\n" && body != "404 page not found\n" || logs != "") {
				t.Errorf("refusal: body %q, logs %q; want only the refusal", body, logs)
			}
			if tt.wantCode == http.StatusOK && !strings.Contains(logs, tt.giveErr.Error()) {
				t.Errorf("logs %q, want the cause", logs)
			}
		})
	}
}

func TestPanelFailureIsHidden(t *testing.T) {
	p := demoPanel()
	p.listErr = errors.New("disk on fire at /secret/path")
	for _, path := range []string{"/", "/servers/1", "/servers/1/state"} {
		rec, logs := serve(p, http.MethodGet, path, false)
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("GET %s: status %d, want 500", path, rec.Code)
		}
		if body := rec.Body.String(); strings.Contains(body, "/secret/path") || strings.Contains(body, "server-state") {
			t.Errorf("GET %s: body %q; want only a generic error", path, body)
		}
		if !strings.Contains(logs, "disk on fire") {
			t.Errorf("GET %s: logs %q, want the error", path, logs)
		}
	}
	rec, _ := serve(p, http.MethodPost, "/servers/1/stop", true)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("POST stop with a failing panel: status %d, want 500", rec.Code)
	}
}

func TestStateView(t *testing.T) {
	tests := []struct {
		state     nodeapi.State
		wantClass string
		wantStart bool
		wantStop  bool
	}{
		{state: nodeapi.StateStopped, wantClass: "state-stopped", wantStart: true},
		{state: nodeapi.StateStarting, wantClass: "state-starting", wantStop: true},
		{state: nodeapi.StateRunning, wantClass: "state-running", wantStop: true},
		{state: nodeapi.StateStopping, wantClass: "state-stopping"},
		{state: nodeapi.StateCrashed, wantClass: "state-crashed", wantStart: true},
		{state: nodeapi.StateSleeping, wantClass: "state-sleeping", wantStart: true, wantStop: true},
		{state: "bogus", wantClass: ""},
	}
	for _, tt := range tests {
		t.Run(string(tt.state), func(t *testing.T) {
			v := stateView(panel.CLI, panel.Server{ID: 7, State: tt.state}, "oops")
			if v.Label != string(tt.state) || v.Class != tt.wantClass || v.CanStart != tt.wantStart || v.CanStop != tt.wantStop {
				t.Errorf("stateView = %+v; want class %q, start %t, stop %t", v, tt.wantClass, tt.wantStart, tt.wantStop)
			}
			if v.StateURL != "/servers/7/state?shown="+string(tt.state) || v.StartURL != "/servers/7/start" || v.StopURL != "/servers/7/stop" || v.Error != "oops" {
				t.Errorf("stateView URLs or error = %+v", v)
			}
		})
	}
}

// TestEveryStateHasItsColour checks that the stylesheet colours each
// state's class, as brand.md asks.
func TestEveryStateHasItsColour(t *testing.T) {
	css, err := fs.ReadFile(static.FS, "css/cblstk.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range nodeapi.States() {
		if class := "." + stateClass(s); !regexp.MustCompile(regexp.QuoteMeta(class) + `\s*[,{]`).Match(css) {
			t.Errorf("cblstk.css has no rule for %s", class)
		}
	}
}

func TestPathID(t *testing.T) {
	tests := []struct {
		give   string
		wantID int64
		wantOK bool
	}{
		{give: "7", wantID: 7, wantOK: true},
		{give: "1", wantID: 1, wantOK: true},
		{give: "0", wantOK: false},
		{give: "-1", wantOK: false},
		{give: "abc", wantOK: false},
		{give: "", wantOK: false},
		{give: "99999999999999999999", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.give, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.SetPathValue("id", tt.give)
			id, ok := pathID(r)
			if ok != tt.wantOK || (ok && id != tt.wantID) {
				t.Errorf("pathID(%q) = %d, %t; want %d, %t", tt.give, id, ok, tt.wantID, tt.wantOK)
			}
		})
	}
}

func (f *fakePanel) SendCommand(context.Context, panel.Actor, int64, string) error { return nil }

func (f *fakePanel) Console(context.Context, panel.Actor, int64) ([]byte, <-chan []byte, error) {
	closed := make(chan []byte)
	close(closed)
	return nil, closed, nil
}

func (f *fakePanel) Stats(ctx context.Context, by panel.Actor, id int64) (panel.ServerStats, error) {
	if _, err := f.Server(ctx, by, id); err != nil {
		return panel.ServerStats{}, err
	}
	return f.stats, f.statsErr
}
