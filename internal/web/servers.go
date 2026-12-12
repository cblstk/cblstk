package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/a-h/templ"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// Panel is what the web layer needs from the panel. *panel.Service
// implements it.
type Panel interface {
	Servers(ctx context.Context) ([]panel.Server, error)
	Server(ctx context.Context, id int64) (panel.Server, error)
	Start(ctx context.Context, id int64) error
	Stop(ctx context.Context, id int64) error
	SendCommand(ctx context.Context, id int64, cmd string) error
	Console(ctx context.Context, id int64) (history []byte, live <-chan []byte, err error)
}

// pages serves the server list, server pages, state fragments and actions.
type pages struct {
	panel Panel
	log   *slog.Logger
}

func (p *pages) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", p.serverList)
	mux.HandleFunc("GET /servers/{id}", p.serverPage)
	mux.HandleFunc("GET /servers/{id}/state", p.serverState)
	mux.HandleFunc("POST /servers/{id}/start", p.action("start", p.panel.Start))
	mux.HandleFunc("POST /servers/{id}/stop", p.action("stop", p.panel.Stop))
	mux.HandleFunc("GET /servers/{id}/console", p.console)
}

func (p *pages) serverList(w http.ResponseWriter, r *http.Request) {
	list, err := p.panel.Servers(r.Context())
	if err != nil {
		p.fail(w, r, err)
		return
	}
	rows := make([]templates.ServerRow, 0, len(list))
	for _, s := range list {
		rows = append(rows, templates.ServerRow{
			Name: s.Name, URL: serverURL(s.ID), StateLabel: string(s.State),
			StateClass: stateClass(s.State), MemMB: s.MemLimitMB, Port: s.Port,
		})
	}
	p.render(w, r, templates.ServerList(rows))
}

func (p *pages) serverPage(w http.ResponseWriter, r *http.Request) {
	srv, ok := p.server(w, r)
	if !ok {
		return
	}
	p.render(w, r, templates.Server(templates.ServerPage{
		Name: srv.Name, Dir: srv.Dir, MemMB: srv.MemLimitMB, Port: srv.Port,
		State: stateView(srv, ""), ConsoleURL: serverURL(srv.ID) + "/console",
	}))
}

func (p *pages) serverState(w http.ResponseWriter, r *http.Request) {
	if srv, ok := p.server(w, r); ok {
		p.render(w, r, templates.State(stateView(srv, "")))
	}
}

// action runs act on the server in the path. htmx gets the new state block,
// with the failure if act failed; a plain form post is redirected back to
// the server page.
func (p *pages) action(verb string, act func(context.Context, int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		err := act(r.Context(), id)
		if errors.Is(err, panel.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		message := ""
		if err != nil {
			p.log.Warn("server action failed", "action", verb, "server_id", id, "err", err)
			message = fmt.Sprintf("Could not %s: %v", verb, err)
		}
		if r.Header.Get("HX-Request") != "true" {
			http.Redirect(w, r, serverURL(id), http.StatusSeeOther)
			return
		}
		srv, err := p.panel.Server(r.Context(), id)
		if err != nil {
			p.fail(w, r, err)
			return
		}
		p.render(w, r, templates.State(stateView(srv, message)))
	}
}

// server loads the server in the path, answering 404 or 500 itself when it
// cannot.
func (p *pages) server(w http.ResponseWriter, r *http.Request) (panel.Server, bool) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return panel.Server{}, false
	}
	srv, err := p.panel.Server(r.Context(), id)
	if err != nil {
		p.fail(w, r, err)
		return panel.Server{}, false
	}
	return srv, true
}

// fail answers 404 for a missing server and 500 otherwise.
func (p *pages) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, panel.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	internalError(w, r, p.log, err)
}

func (p *pages) render(w http.ResponseWriter, r *http.Request, c templ.Component) {
	render(w, r, p.log, http.StatusOK, c)
}

// render writes c with status, only if it renders completely.
func render(w http.ResponseWriter, r *http.Request, log *slog.Logger, status int, c templ.Component) {
	var buf bytes.Buffer
	if err := c.Render(r.Context(), &buf); err != nil {
		internalError(w, r, log, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// internalError answers 500. The cause goes to the log, never to the
// browser.
func internalError(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// pathID reads a positive server id from the path.
func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func serverURL(id int64) string {
	return "/servers/" + strconv.FormatInt(id, 10)
}

// stateClass is the CSS class for a state's colour; none for an unknown one.
func stateClass(s nodeapi.State) string {
	if !s.Valid() {
		return ""
	}
	return "state-" + string(s)
}

// stateView is srv's state block. Start and Stop are offered exactly when
// the lifecycle allows them.
func stateView(srv panel.Server, errMessage string) templates.StateView {
	base := serverURL(srv.ID)
	_, startErr := nodeapi.Transition(srv.State, nodeapi.EventStart)
	_, stopErr := nodeapi.Transition(srv.State, nodeapi.EventStop)
	return templates.StateView{
		Label: string(srv.State), Class: stateClass(srv.State),
		StateURL: base + "/state", StartURL: base + "/start", StopURL: base + "/stop",
		CanStart: startErr == nil, CanStop: stopErr == nil, Error: errMessage,
	}
}
