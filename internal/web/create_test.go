package web

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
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

func (f *fakePanel) Create(_ context.Context, by panel.Actor, cs panel.CreateServer) (panel.Server, error) {
	f.saw(by)
	f.created = append(f.created, cs)
	if f.createErr != nil && !f.createdAnyway {
		return panel.Server{}, f.createErr
	}
	return panel.Server{ID: 3, Name: cs.Name}, f.createErr
}

func (f *fakePanel) Versions(_ context.Context, by panel.Actor, l loaders.Loader) ([]string, error) {
	f.saw(by)
	if !by.Admin {
		return nil, panel.ErrForbidden
	}
	return map[loaders.Loader][]string{loaders.Vanilla: {"26.4", "26.3"}, loaders.Forge: {"26.3", "1.21"}, loaders.Paper: {"26.2"}}[l], f.sourceErr
}

func (f *fakePanel) Java(_ context.Context, game string) (int, error) {
	return map[string]int{"26.4": 25, "26.3": 25, "1.21": 21}[game], errors.Join(f.sourceErr, f.javaErr)
}

func (f *fakePanel) Channel(context.Context, loaders.Loader, string) (loaders.Channel, error) {
	return cmp.Or(f.channel, loaders.Stable), f.channelErr
}

func (f *fakePanel) FreePort(_ context.Context, by panel.Actor) (int, error) {
	f.saw(by)
	if !by.Admin {
		return 0, panel.ErrForbidden
	}
	return 25567, nil
}

func TestNewServerPage(t *testing.T) {
	rec, _ := serve(demoPanel(), http.MethodGet, "/servers/new", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	wantBody(t, rec.Body.String(),
		"<title>New server - Cobblestack</title>",
		`<option value="vanilla" selected>Vanilla</option>`, `<option value="neoforge">NeoForge</option>`,
		`<input type="hidden" name="loader" value="vanilla">`,
		`<option value="26.4" selected>26.4</option>`, `<option value="26.3">26.3</option>`,
		`data-testid="needs-java">Needs Java 25`,
		`name="port" min="1" max="65535" value="25567"`,
		`name="memory" min="512" max="65536" value="4096"`,
		`name="java" value="java"`,
		`name="eula" value="yes" required`, "https://aka.ms/MinecraftEULA",
	)
}

// TestNewServerBoxes checks that the form is in boxes, and that what its browser sends
// has one loader, though choosing another is a form of its own.
func TestNewServerBoxes(t *testing.T) {
	for path, want := range map[string][]string{
		"/servers/new":               {"Software", "Server", "Machine"},
		"/servers/new?pack=pversio1": {"Modpack", "Server", "Machine"},
		"/servers/new/modpacks?q=x":  {"Find on Modrinth"},
	} {
		rec, _ := serve(packPanel(t), http.MethodGet, path, false)
		if got := boxes(t, rec.Body); !slices.Equal(got, want) {
			t.Errorf("%s: boxes %q, want %q", path, got, want)
		}
	}

	doc := open(t, demoPanel(), "/servers/new?loader=forge")
	form := find(doc, func(n *html.Node) bool { return n.Data == "form" && attr(n, "action") == "/servers" })[0]
	sent := 0
	for _, f := range find(form, func(n *html.Node) bool { return attr(n, "name") == "loader" }) {
		if other := attr(f, "form"); other == "" {
			sent++
		} else if len(find(doc, func(n *html.Node) bool {
			return n.Data == "form" && attr(n, "id") == other && attr(n, "method") == "get" && attr(n, "action") == "/servers/new"
		})) != 1 {
			t.Errorf("the loader is for the form %q, which isn't there", other)
		}
	}
	if sent != 1 {
		t.Errorf("the form sends %d loaders, want one", sent)
	}
}

func TestNewServerVersions(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		sourceErr error
		want      []string
		wantNot   string
	}{
		{
			name: "another loader", path: "/servers/new/versions?loader=forge",
			want:    []string{`<input type="hidden" name="loader" value="forge">`, `<option value="26.3" selected>`, `<option value="1.21">`},
			wantNot: "26.4",
		},
		{
			name: "another version", path: "/servers/new/versions?loader=forge&version=1.21",
			want: []string{`<option value="1.21" selected>`, "Needs Java 21"},
		},
		{
			name: "a version the loader lacks", path: "/servers/new/versions?loader=forge&version=26.4",
			want: []string{`<option value="26.3" selected>`}, wantNot: "26.4",
		},
		{
			name: "source down", path: "/servers/new/versions?loader=forge", sourceErr: fmt.Errorf("%w: dial tcp", panel.ErrSource),
			want: []string{`data-testid="versions-error"`}, wantNot: "<option",
		},
		{
			name: "without JavaScript", path: "/servers/new?loader=forge",
			want: []string{"<title>", `<option value="forge" selected>`, `<option value="26.3" selected>`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.sourceErr = tt.sourceErr
			rec, logs := serve(p, http.MethodGet, tt.path, false)
			body := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d", rec.Code)
			}
			wantBody(t, body, tt.want...)
			if tt.wantNot != "" && strings.Contains(body, tt.wantNot) {
				t.Errorf("body contains %q: %s", tt.wantNot, body)
			}
			if tt.sourceErr != nil && !strings.Contains(logs, "dial tcp") {
				t.Errorf("logs = %q, want the cause", logs)
			}
		})
	}
	for _, path := range []string{"/servers/new/versions?loader=quilt", "/servers/new/versions", "/servers/new?loader=quilt"} {
		want := http.StatusBadRequest
		if rec, _ := serve(demoPanel(), http.MethodGet, path, false); rec.Code != want {
			t.Errorf("GET %s: status %d, want %d", path, rec.Code, want)
		}
	}
}

// TestUnstableWarning checks that a version without a stable build says so as
// soon as it is chosen, for a new server and for an upgrade, and that only
// then there is something to accept.
func TestUnstableWarning(t *testing.T) {
	const accept = `<input type="checkbox" name="unstable" value="yes" required>`
	pages := map[string]string{
		"/servers/new?loader=forge": "26.3", "/servers/new/versions?loader=forge&version=1.21": "1.21",
		"/servers/1/upgrades?version=26.3": "26.3", "/servers/1/settings?upgrade=show": "26.4",
	}
	for path, game := range pages {
		for channel, want := range map[loaders.Channel]string{
			loaders.Stable: "", loaders.Alpha: "only alpha builds for " + game, loaders.Beta: "only beta builds for " + game,
			loaders.Unrecommended: "recommends no build for " + game,
		} {
			p := fabricPanel("")
			p.channel = channel
			rec, _ := serve(p, http.MethodGet, path, false)
			body := rec.Body.String()
			if got := strings.Contains(body, `data-testid="unstable"`); got != (want != "") || got != strings.Contains(body, accept) || !strings.Contains(body, want) {
				t.Errorf("%s, %s: a warning: %v, want %q and a box to tick: %s", path, channel, got, want, body)
			}
		}
	}

	p := demoPanel()
	p.channel, p.channelErr = "", errors.New("dial tcp")
	rec, logs := serve(p, http.MethodGet, "/servers/new?loader=forge", false)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `data-testid="unstable"`) || !strings.Contains(logs, "dial tcp") {
		t.Errorf("not known: status %d, logs %q; want the form without a warning, and why", rec.Code, logs)
	}
}

// TestTheJavaHint checks that the hint is left out when it is not known, and
// that only a failure to look it up is logged.
func TestTheJavaHint(t *testing.T) {
	for _, tt := range []struct {
		name, loader string
		err          error
		options      int
		want         bool
	}{
		{name: "known", loader: "forge", options: 2, want: true},
		{name: "not known", loader: "paper", options: 1},
		{name: "source down", loader: "forge", err: errors.New("dial tcp"), options: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.javaErr = tt.err
			rec, logs := serve(p, http.MethodGet, "/servers/new/versions?loader="+tt.loader, true)
			body := rec.Body.String()
			if got := strings.Contains(body, "Needs Java"); got != tt.want {
				t.Errorf("a hint: %v, want %v: %s", got, tt.want, body)
			}
			if got := strings.Count(body, "<option"); got != tt.options {
				t.Errorf("%d versions to choose from, want %d", got, tt.options)
			}
			if got := strings.Contains(logs, "look up the Java version"); got != (tt.err != nil) {
				t.Errorf("logs = %q, want a warning: %v", logs, tt.err != nil)
			}
		})
	}
}

// createForm is the form as a browser sends it, with changes.
func createForm(change url.Values) url.Values {
	form := url.Values{
		"name": {"smp2"}, "loader": {"forge"}, "version": {"26.3"}, "memory": {"4096"}, "port": {"25567"},
		"java": {"java"}, "java_args": {""}, "owner": {""}, "eula": {"yes"},
	}
	for k, v := range change {
		form[k] = v
	}
	return form
}

func TestCreateServer(t *testing.T) {
	p := demoPanel()
	h := func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, &fakeAccounts{}, log) }
	form := createForm(url.Values{"java": {" /opt/java25/bin/java "}, "java_args": {" -Xss1M  -Dx=y "}, "owner": {" bob "}})
	rec, _ := request(h, http.MethodPost, "/servers", goodToken, form, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/servers/3" {
		t.Errorf("status %d to %q, want the new server's page", rec.Code, rec.Header().Get("Location"))
	}
	want := "[{Name:smp2 Pack: Loader:forge Game:26.3 JavaPath:/opt/java25/bin/java JavaArgs:[-Xss1M -Dx=y] Port:25567 MemLimitMB:4096 Owner:bob AcceptEULA:true AcceptUnstable:false}]"
	if got := fmt.Sprintf("%+v", p.created); got != want {
		t.Errorf("created %s, want %s", got, want)
	}
	if !p.askedBy(panel.Actor{UserID: alice.ID, Admin: true}) {
		t.Errorf("asked by %v, want alice", p.actors)
	}
}

func TestCreateServer_Unstable(t *testing.T) {
	for give, want := range map[string]bool{"yes": true, "no": false, "": false} {
		p := demoPanel()
		if rec, _ := request(panelHandler(p), http.MethodPost, "/servers", goodToken, createForm(url.Values{"unstable": {give}}), nil); rec.Code != http.StatusSeeOther {
			t.Errorf("status %d", rec.Code)
		}
		if len(p.created) != 1 || p.created[0].AcceptUnstable != want {
			t.Errorf("unstable=%q: created %+v, want it accepted: %v", give, p.created, want)
		}
	}
}

func TestCreateServer_Refused(t *testing.T) {
	tests := []struct {
		name     string
		give     url.Values
		err      error
		wantCode int
		want     []string
	}{
		{
			name: "bad values", give: url.Values{"port": {"high"}, "name": {"<b>"}},
			err:      &panel.ProblemsError{What: panel.ErrInvalidServer, Problems: []string{"name must be so", "port must be so"}},
			wantCode: http.StatusBadRequest,
			want: []string{
				`data-testid="new-server-problem">name must be so`, `data-testid="new-server-problem">port must be so`,
				`value="high"`, `value="&lt;b&gt;"`, `<option value="forge" selected>`, `<option value="26.3" selected>`, `name="eula" value="yes" required checked`,
			},
		},
		{name: "no EULA", give: url.Values{"eula": nil}, err: panel.ErrEULA, wantCode: http.StatusBadRequest, want: []string{"EULA", `name="eula" value="yes" required>`}},
		{name: "no build", err: loaders.ErrNoBuild, wantCode: http.StatusBadRequest, want: []string{"no build for that Minecraft version"}},
		{name: "unstable", err: panel.ErrUnstable, wantCode: http.StatusBadRequest, want: []string{"no stable build yet", `name="unstable" value="yes" required>`}},
		{name: "another problem once unstable is accepted", give: url.Values{"unstable": {"yes"}}, err: panel.ErrNameTaken, wantCode: http.StatusConflict, want: []string{`name="unstable" value="yes" required checked>`}},
		{name: "unknown owner", give: url.Values{"owner": {"nobody"}}, err: panel.ErrUserNotFound, wantCode: http.StatusBadRequest, want: []string{"No user has that name", `value="nobody"`}},
		{name: "taken name", err: panel.ErrNameTaken, wantCode: http.StatusConflict, want: []string{"name already taken"}},
		{name: "taken port", err: fmt.Errorf("create server: %w", fmt.Errorf("%w: server demo has port 25565", panel.ErrPortTaken)), wantCode: http.StatusConflict, want: []string{`problem">server port already taken: server demo has port 25565`}},
		{name: "taken directory", err: panel.ErrDirTaken, wantCode: http.StatusConflict, want: []string{"directory already taken"}},
		{name: "source down", err: fmt.Errorf("%w: dial tcp", panel.ErrSource), wantCode: http.StatusBadGateway, want: []string{"read right now"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.createErr, p.channel = tt.err, loaders.Beta
			h := func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, &fakeAccounts{}, log) }
			rec, _ := request(h, http.MethodPost, "/servers", goodToken, createForm(tt.give), nil)
			if rec.Code != tt.wantCode {
				t.Errorf("status %d, want %d", rec.Code, tt.wantCode)
			}
			wantBody(t, rec.Body.String(), append(tt.want, `data-testid="new-server"`)...)
		})
	}
}

func TestCreateServer_Bare(t *testing.T) {
	tests := []struct {
		name     string
		method   string // default POST /servers
		path     string
		token    string
		give     url.Values
		err      error
		wantCode int
		wantLogs string
	}{
		{name: "page by a user", method: "GET", path: "/servers/new", token: bobToken, wantCode: http.StatusForbidden},
		{name: "versions by a user", method: "GET", path: "/servers/new/versions?loader=forge", token: bobToken, wantCode: http.StatusForbidden},
		{name: "create by a user", token: bobToken, err: panel.ErrForbidden, wantCode: http.StatusForbidden},
		{name: "no modpack", token: goodToken, give: url.Values{"pack": {"../x"}}, wantCode: http.StatusBadRequest},
		{name: "page of no modpack", method: "GET", path: "/servers/new?pack=..%2Fx", token: goodToken, wantCode: http.StatusBadRequest},
		{name: "page of a modpack by a user", method: "GET", path: "/servers/new?pack=pversio1", token: bobToken, wantCode: http.StatusForbidden},
		{name: "unknown loader", token: goodToken, give: url.Values{"loader": {"quilt"}}, wantCode: http.StatusBadRequest},
		{name: "oversized", token: goodToken, give: url.Values{"java_args": {strings.Repeat("x", maxForm)}}, wantCode: http.StatusBadRequest},
		{name: "database down", token: goodToken, err: errors.New("disk on fire"), wantCode: http.StatusInternalServerError, wantLogs: "disk on fire"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.createErr = tt.err
			h := func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, &fakeAccounts{}, log) }
			method, path, form := http.MethodPost, "/servers", createForm(tt.give)
			if tt.method != "" {
				method, path, form = tt.method, tt.path, nil
			}
			rec, logs := request(h, method, path, tt.token, form, nil)
			if rec.Code != tt.wantCode || strings.Contains(rec.Body.String(), "<") || strings.Contains(rec.Body.String(), "fire") {
				t.Errorf("status %d, body %q; want a bare %d", rec.Code, rec.Body.String(), tt.wantCode)
			}
			if !strings.Contains(logs, tt.wantLogs) {
				t.Errorf("logs = %q, want %q", logs, tt.wantLogs)
			}
		})
	}
}

// TestCreateServer_NotInstalled checks that a server that exists is shown,
// even if its install did not start.
func TestCreateServer_NotInstalled(t *testing.T) {
	p := demoPanel()
	p.createErr, p.createdAnyway = nodeapi.ErrBusy, true
	h := func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, &fakeAccounts{}, log) }
	rec, logs := request(h, http.MethodPost, "/servers", goodToken, createForm(nil), nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/servers/3" || !strings.Contains(logs, "busy") {
		t.Errorf("status %d to %q, logs %q; want the server's page and a log line", rec.Code, rec.Header().Get("Location"), logs)
	}
}

func TestServerList_NewServer(t *testing.T) {
	for _, tt := range []struct {
		token string
		want  bool
	}{{goodToken, true}, {bobToken, false}} {
		for _, p := range []*fakePanel{demoPanel(), {}} {
			rec, _ := serveAs(tt.token, p, http.MethodGet, "/", false)
			if got := strings.Contains(rec.Body.String(), `href="/servers/new"`); got != tt.want {
				t.Errorf("link for %s with %d servers: %v, want %v", tt.token, len(p.servers), got, tt.want)
			}
		}
	}
}
