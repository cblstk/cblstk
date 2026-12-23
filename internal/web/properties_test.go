package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

func (f *fakePanel) Properties(ctx context.Context, by panel.Actor, id int64) (panel.Properties, error) {
	return f.properties, f.fileTask(ctx, by, id, "properties")
}

func (f *fakePanel) SetProperties(ctx context.Context, by panel.Actor, id int64, sum string, values map[string]string) error {
	return errors.Join(f.fileTask(ctx, by, id, "set %s %v", sum, values), f.setErr)
}

// propertiesPanel is a stopped server with a property of each kind.
func propertiesPanel() *fakePanel {
	p := fabricPanel(panel.RoleOwner)
	p.properties = panel.Properties{Sum: "new-sum", Fields: []panel.Property{
		{Key: "motd", Label: "Message", Kind: panel.PropertyText, Value: `a "b"`},
		{Key: "max-players", Label: "Player limit", Kind: panel.PropertyNumber, Min: 0, Max: 100, Value: "20"},
		{Key: "pvp", Label: "PvP", Kind: panel.PropertyChoice, Choices: []string{"true", "false"}, Value: "false"},
		{Key: "level-type", Label: "World type", Kind: panel.PropertyChoice, Choices: []string{"minecraft:large_biomes"}},
	}}
	return p
}

func TestPropertiesPage(t *testing.T) {
	p := propertiesPanel()
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/properties", false)
	body := rec.Body.String()
	wantBody(t, body,
		`name="sum" value="new-sum"`, `name="set.motd" value="a &#34;b&#34;"`,
		`<input type="number" name="set.max-players" min="0" max="100" value="20" required>`,
		`<option value="true">on</option><option value="false" selected>off</option>`, `<option value="minecraft:large_biomes">large biomes</option>`,
		`href="/servers/1/files/edit?path=server.properties"`,
	)
	for _, id := range []string{"properties-new", "properties-running", "properties-notice", "properties-problem", "properties-again"} {
		if strings.Contains(body, `data-testid="`+id+`"`) {
			t.Errorf("the page has %s", id)
		}
	}

	p.properties.New, p.properties.Sum, p.servers[0].State = true, "", nodeapi.StateRunning
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/properties", false)
	wantBody(t, rec.Body.String(), `data-testid="properties-new"`, `data-testid="properties-running"`)
	if strings.Contains(rec.Body.String(), `data-testid="properties-text"`) {
		t.Error("a file that is not there is offered as text")
	}
}

func TestSetProperties(t *testing.T) {
	form := url.Values{"sum": {"old-sum"}, "set.motd": {"typed"}, "set.pvp": {"true"}, "other": {"x"}}
	tests := []struct {
		name      string
		err       error
		wantCode  int
		want      []string
		wantAgain bool
	}{
		{name: "saved", wantCode: http.StatusOK, want: []string{`data-testid="properties-notice">Saved.</p>`, `value="new-sum"`, `value="a &#34;b&#34;"`}},
		{
			name: "wrong values", err: &panel.ProblemsError{What: panel.ErrInvalidProperties, Problems: []string{"one", "two"}}, wantCode: http.StatusBadRequest,
			want: []string{`data-testid="properties-problem">one</li>`, `data-testid="properties-problem">two</li>`, `value="old-sum"`, `value="typed"`, `<option value="true" selected>on</option>`},
		},
		{
			name: "changed meanwhile", err: nodeapi.ErrFileChanged, wantCode: http.StatusConflict, wantAgain: true,
			want: []string{"Could not save the settings: the file has changed since it was opened", `value="old-sum"`, `value="typed"`},
		},
		{name: "a failure", err: errors.New("dial /run/secret"), wantCode: http.StatusInternalServerError, want: []string{"Could not save the settings: internal error.", `value="typed"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := propertiesPanel()
			p.setErr = tt.err
			rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/properties", bobToken, form, nil)
			body := rec.Body.String()
			if want := []string{"set old-sum map[motd:typed pvp:true]", "properties"}; rec.Code != tt.wantCode || !slices.Equal(p.tasks, want) {
				t.Errorf("status %d, asked %q; want %d, %q", rec.Code, p.tasks, tt.wantCode, want)
			}
			wantBody(t, body, tt.want...)
			if got := strings.Contains(body, `data-testid="properties-again"`); got != tt.wantAgain {
				t.Errorf("a link to the settings as they are: %t, want %t", got, tt.wantAgain)
			}
			if strings.Contains(body, "/run/secret") {
				t.Error("the page names a path of the machine")
			}
		})
	}
}

func TestPropertiesThatCantBeRead(t *testing.T) {
	p := propertiesPanel()
	p.fileErr = nodeapi.ErrBusy
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/properties", false)
	if rec.Code != http.StatusConflict {
		t.Errorf("status %d, want 409", rec.Code)
	}
	wantBody(t, rec.Body.String(), "Could not read the settings:")
	if strings.Contains(rec.Body.String(), `data-testid="properties"`) {
		t.Error("there is a form without settings")
	}
}
