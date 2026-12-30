package web

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// TestServerList_Look checks that few servers are cards and many are rows, and that
// each of them says the same either way.
func TestServerList_Look(t *testing.T) {
	for servers, wantRows := range map[int]bool{1: false, 8: false, 9: true} {
		t.Run(fmt.Sprint(servers), func(t *testing.T) {
			p := serversInStates(servers)
			doc := open(t, p, "/")
			cards, rows := byTestID(doc, "server-card"), byTestID(doc, "server-row")
			if (len(rows) > 0) != wantRows || len(cards)+len(rows) != servers {
				t.Fatalf("%d cards and %d rows of %d servers", len(cards), len(rows), servers)
			}
			ids := map[string]bool{}
			for i, one := range slices.Concat(cards, rows) {
				srv := p.servers[i]
				if to := goesTo(one); !slices.Equal(to, []string{serverURL(srv.ID)}) {
					t.Errorf("server %d leads to %q", srv.ID, to)
				}
				if words := spoken(one); !strings.Contains(words, srv.Name) || !strings.Contains(words, string(srv.State)) || !strings.Contains(words, fmt.Sprint(srv.Port)) {
					t.Errorf("server %d says %q, want its name, state and port", srv.ID, words)
				}
				// Without an id of its own a link or button loses the focus at every refresh.
				for _, n := range find(one, func(n *html.Node) bool { return n.Data == "a" || n.Data == "button" }) {
					if id := attr(n, "id"); id == "" || ids[id] {
						t.Errorf("server %d has %q with the id %q, which is none or not its own", srv.ID, spoken(n), id)
					}
					ids[attr(n, "id")] = true
				}
			}
		})
	}
}

// TestServerList_Facts checks what a card says of players and memory: what is used
// while the server has a process, and what it may use otherwise.
func TestServerList_Facts(t *testing.T) {
	unknown := runningStats()
	unknown.Node.Players = nodeapi.Players{}
	for _, tt := range []struct {
		name            string
		state           nodeapi.State
		stats           panel.ServerStats
		err             error
		players, memory string
	}{
		{name: "running", state: nodeapi.StateRunning, stats: runningStats(), players: "3 / 20", memory: " of 2048 MB"},
		{name: "players not known", state: nodeapi.StateRunning, stats: unknown, players: "unknown", memory: " of 2048 MB"},
		{name: "no stats", state: nodeapi.StateRunning, err: errors.New("/sys/secret: denied"), players: "unknown", memory: "up to 2048 MB"},
		{name: "stopped", state: nodeapi.StateStopped, stats: runningStats(), players: "none", memory: "up to 2048 MB"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.servers = p.servers[:1]
			p.servers[0].State, p.stats, p.statsErr = tt.state, tt.stats, tt.err
			doc := open(t, p, "/")
			if got := spoken(byTestID(doc, "list-players")[0]); got != tt.players {
				t.Errorf("players %q, want %q", got, tt.players)
			}
			if got := spoken(byTestID(doc, "list-memory")[0]); !strings.HasSuffix(got, tt.memory) || strings.HasPrefix(got, " ") {
				t.Errorf("memory %q, want it to end in %q", got, tt.memory)
			}
		})
	}
}

// TestServerList_Buttons checks who can start and stop servers from the list.
func TestServerList_Buttons(t *testing.T) {
	for role, want := range map[panel.Role]int{panel.RoleViewer: 0, panel.RoleOperator: 1, panel.RoleOwner: 1} {
		for _, servers := range []int{1, 9} {
			p := serversInStates(servers)
			for i := range p.servers {
				p.servers[i].Role = role
			}
			rec, _ := serveAs(bobToken, p, http.MethodGet, "/", false)
			doc := parse(t, rec.Body)
			for _, name := range []string{"start", "stop"} {
				if got := len(byTestID(doc, name)); got != want*servers {
					t.Errorf("%s of %d servers: %d buttons to %s, want %d", role, servers, got, name, want*servers)
				}
			}
		}
	}
}

// TestServerList_Empty checks that each kind of user is told what they can do.
func TestServerList_Empty(t *testing.T) {
	for token, wantNew := range map[string]int{goodToken: 1, bobToken: 0} {
		rec, _ := serveAs(token, &fakePanel{}, http.MethodGet, "/", false)
		doc := parse(t, rec.Body)
		if len(byTestID(doc, "no-servers")) != 1 || len(byTestID(doc, "new-server-link")) != wantNew {
			t.Errorf("%s: %d notes and %d links to make one, want 1 and %d", token, len(byTestID(doc, "no-servers")), len(byTestID(doc, "new-server-link")), wantNew)
		}
	}
}

// TestServerList_Poll checks that the list asks for itself, and gets only itself, for
// the user who asks.
func TestServerList_Poll(t *testing.T) {
	p := demoPanel()
	list := byTestID(open(t, p, "/"), "server-list")[0]
	if get := attr(list, "hx-get"); get != "/servers/list" || attr(list, "hx-trigger") != "every 5s" {
		t.Fatalf("the list asks for %q, %s", get, attr(list, "hx-trigger"))
	}
	p.lists, p.actors = 0, nil
	p.servers[0].State = nodeapi.StateStopping
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/list", true)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "<html") || p.lists != 1 || !p.askedBy(panel.Session{User: bob}.Actor()) {
		t.Errorf("status %d, listed the servers %d times as %v; want only the list, once, as bob", rec.Code, p.lists, p.actors)
	}
	wantBody(t, body, `id="server-list"`, ">stopping<")

	p.listErr = errors.New("disk on fire")
	if rec, logs := serve(p, http.MethodGet, "/servers/list", true); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "fire") || !strings.Contains(logs, "fire") {
		t.Errorf("without a list: status %d, body %q; want 500 and the cause only in the log", rec.Code, rec.Body)
	}
}

// TestServerList_Actions starts servers from the list: the answer is the list as it
// is then, and why it failed is beside it, where a refresh doesn't take it away.
func TestServerList_Actions(t *testing.T) {
	button := byTestID(open(t, demoPanel(), "/"), "start")[1] // of the one that crashed
	form := button.Parent
	if attr(form, "hx-post") != "/servers/2/start?on=list" || attr(form, "action") != attr(form, "hx-post") || attr(form, "hx-target") != "#server-list" {
		t.Fatalf("the form is %v", form.Attr)
	}
	for _, tt := range []struct {
		name, token string
		err         error
		want        string
	}{
		{name: "done", token: goodToken},
		{name: "failed", token: goodToken, err: errors.New("no /secret/java"), want: "smp: Could not start: no /secret/java"},
		{name: "failed for a user", token: bobToken, err: errors.New("no /secret/java"), want: "smp: Could not start: internal error."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.actErr = tt.err
			rec, _ := serveAs(tt.token, p, http.MethodPost, "/servers/2/start?on=list", true)
			doc := parse(t, rec.Body)
			said := byTestID(doc, "list-error")
			if rec.Code != http.StatusOK || !slices.Equal(p.started, []int64{2}) || len(byTestID(doc, "server-list")) != 1 || rec.Header().Get("HX-Trigger") != stateEvent {
				t.Fatalf("status %d, started %v, %d lists, HX-Trigger %q", rec.Code, p.started, len(byTestID(doc, "server-list")), rec.Header().Get("HX-Trigger"))
			}
			if len(said) != 1 || spoken(said[0]) != tt.want || attr(said[0], "hx-swap-oob") == "" {
				t.Errorf("%d times said, want %q in the place of what was there", len(said), tt.want)
			}
			if inList := byTestID(byTestID(doc, "server-list")[0], "list-error"); len(inList) != 0 {
				t.Error("it is in the list, which is replaced every few seconds")
			}

			rec, _ = serveAs(tt.token, p, http.MethodPost, "/servers/2/start?on=list", false)
			if to := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || to != "/" {
				t.Errorf("without JavaScript: status %d to %q, want the start page", rec.Code, to)
			}
		})
	}
	for refusal, want := range map[error]int{panel.ErrForbidden: http.StatusForbidden, panel.ErrNotFound: http.StatusNotFound} {
		p := demoPanel()
		p.actErr = refusal
		if rec, _ := serveAs(bobToken, p, http.MethodPost, "/servers/2/stop?on=list", true); rec.Code != want || strings.Contains(rec.Body.String(), "server-list") {
			t.Errorf("%v: status %d, want a bare %d", refusal, rec.Code, want)
		}
	}
}
