package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// fakePanel serves fixed servers and records actions.
type fakePanel struct {
	servers []panel.Server
	listErr error // returned by Servers and Server when set
	actErr  error // returned by Start and Stop when set
	started []int64
	stopped []int64
}

func (f *fakePanel) Servers(context.Context) ([]panel.Server, error) {
	return f.servers, f.listErr
}

func (f *fakePanel) Server(_ context.Context, id int64) (panel.Server, error) {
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

func (f *fakePanel) Start(ctx context.Context, id int64) error {
	if _, err := f.Server(ctx, id); err != nil {
		return err
	}
	f.started = append(f.started, id)
	return f.actErr
}

func (f *fakePanel) Stop(ctx context.Context, id int64) error {
	if _, err := f.Server(ctx, id); err != nil {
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

// serve sends a request as the panel's own page would, logged in, and
// returns the response and what was logged.
func serve(p Panel, method, path string, htmx bool) (*httptest.ResponseRecorder, string) {
	var logs bytes.Buffer
	h := NewHandler("8080", p, &fakeAccounts{}, slog.New(slog.NewTextHandler(&logs, nil)))
	req := httptest.NewRequest(method, path, nil)
	req.Host = "localhost:8080"
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: goodToken})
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

func TestServerList(t *testing.T) {
	rec, _ := serve(&fakePanel{}, http.MethodGet, "/", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	wantBody(t, rec.Body.String(), `data-testid="no-servers"`, "cblstk server add")

	rec, _ = serve(demoPanel(), http.MethodGet, "/", false)
	body := rec.Body.String()
	if n := strings.Count(body, `data-testid="server-row"`); n != 2 {
		t.Errorf("%d server rows, want 2", n)
	}
	wantBody(t, body,
		`<a href="/servers/1">demo</a>`,
		`<span class="state state-running" data-testid="state">running</span>`,
		`<a href="/servers/2">smp</a>`,
		`<span class="state state-crashed" data-testid="state">crashed</span>`,
		"4096 MB", "25566",
		`<script src="/static/vendor/htmx/htmx.min.js" defer></script>`,
	)
}

func TestServerPage(t *testing.T) {
	rec, _ := serve(demoPanel(), http.MethodGet, "/servers/1", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	wantBody(t, rec.Body.String(),
		"<title>demo - Cobblestack</title>",
		`<h1 data-testid="server-name">demo</h1>`,
		"/data/servers/demo", "2048 MB",
		`hx-get="/servers/1/state" hx-trigger="every 2s"`,
		`action="/servers/1/start" hx-post="/servers/1/start"`,
		`<button type="submit" data-testid="start" disabled>Start</button>`,
		`<button type="submit" data-testid="stop">Stop</button>`,
	)
}

func TestServerNotFound(t *testing.T) {
	for _, path := range []string{"/servers/9", "/servers/0", "/servers/-1", "/servers/abc", "/servers/9/state"} {
		rec, _ := serve(demoPanel(), http.MethodGet, path, false)
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "server-state") {
			t.Errorf("GET %s: status %d, body %q; want a bare 404", path, rec.Code, rec.Body)
		}
	}
	for _, path := range []string{"/servers/9/start", "/servers/abc/stop"} {
		if rec, _ := serve(demoPanel(), http.MethodPost, path, true); rec.Code != http.StatusNotFound {
			t.Errorf("POST %s: status %d, want 404", path, rec.Code)
		}
	}
}

func TestStateFragment(t *testing.T) {
	rec, _ := serve(demoPanel(), http.MethodGet, "/servers/2/state", true)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "<html") {
		t.Fatalf("status %d, body %q; want only the fragment", rec.Code, body)
	}
	wantBody(t, body,
		`id="server-state"`,
		`<button type="submit" data-testid="start">Start</button>`,
		`<button type="submit" data-testid="stop" disabled>Stop</button>`,
	)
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
			if !strings.Contains(logs, tt.wantLog) {
				t.Errorf("logs %q, want %q", logs, tt.wantLog)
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
		{state: "bogus", wantClass: ""},
	}
	for _, tt := range tests {
		t.Run(string(tt.state), func(t *testing.T) {
			v := stateView(panel.Server{ID: 7, State: tt.state}, "oops")
			if v.Label != string(tt.state) || v.Class != tt.wantClass || v.CanStart != tt.wantStart || v.CanStop != tt.wantStop {
				t.Errorf("stateView = %+v; want class %q, start %t, stop %t", v, tt.wantClass, tt.wantStart, tt.wantStop)
			}
			if v.StateURL != "/servers/7/state" || v.StartURL != "/servers/7/start" || v.StopURL != "/servers/7/stop" || v.Error != "oops" {
				t.Errorf("stateView URLs or error = %+v", v)
			}
		})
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

func (f *fakePanel) SendCommand(context.Context, int64, string) error { return nil }

func (f *fakePanel) Console(context.Context, int64) ([]byte, <-chan []byte, error) {
	closed := make(chan []byte)
	close(closed)
	return nil, closed, nil
}
