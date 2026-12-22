package control

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"

	"git.h0stb3rry.org/cblstk/cblstk/internal/httpserve"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/internal/unixsock"
)

// maxBody caps a request: the longest one is a server with its Java
// arguments.
const maxBody = 64 << 10

// Panel is what the socket offers of the panel. *panel.Service implements it.
type Panel interface {
	Create(ctx context.Context, by panel.Actor, cs panel.CreateServer) (panel.Server, error)
	Edit(ctx context.Context, by panel.Actor, id int64, e panel.Edit) error
	RetryInstall(ctx context.Context, by panel.Actor, id int64) error
	Delete(ctx context.Context, by panel.Actor, id int64, confirm string) error
	Backups(ctx context.Context, by panel.Actor, id int64) (nodeapi.Backups, error)
}

// answer is every response's body.
type answer struct {
	ID         int64  `json:"id,omitempty"`  // the server created
	Dir        string `json:"dir,omitempty"` // and its directory
	Installing bool   `json:"installing,omitempty"`
	Failed     bool   `json:"failed,omitempty"` // the last install did
	Error      string `json:"error,omitempty"`
}

// deletion is the body of a request to delete a server.
type deletion struct {
	Confirm string `json:"confirm"` // the server's name
}

// Serve answers on ln, a Unix socket, until ctx ends.
func Serve(ctx context.Context, ln net.Listener, p Panel, log *slog.Logger) error {
	return serve(ctx, ln, p, log, peerUID)
}

type uidKey struct{}

// serve is Serve, with uidOf telling who made a connection.
func serve(ctx context.Context, ln net.Listener, p Panel, log *slog.Logger, uidOf func(net.Conn) (int, bool)) error {
	return httpserve.Run(ctx, ln, &http.Server{
		Handler: onlyUser(os.Getuid(), handler(p, log)),
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			if uid, ok := uidOf(conn); ok {
				return context.WithValue(ctx, uidKey{}, uid)
			}
			return ctx
		},
	})
}

// peerUID is the user at the other end of conn, as the kernel knows them.
func peerUID(conn net.Conn) (int, bool) {
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, false
	}
	cred, err := unixsock.Peer(unix)
	if err != nil {
		return 0, false
	}
	return int(cred.Uid), true
}

// onlyUser answers 403 to everyone but the user uid, root included, and to a
// connection whose user is not known.
func onlyUser(uid int, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if peer, ok := r.Context().Value(uidKey{}).(int); !ok || peer != uid {
			respond(w, http.StatusForbidden, answer{Error: "only the user cblstk runs as may do this"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func handler(p Panel, log *slog.Logger) http.Handler {
	h := &handlers{panel: p, log: log}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /servers", h.create)
	mux.HandleFunc("POST /servers/{id}/edit", h.edit)
	mux.HandleFunc("POST /servers/{id}/install", h.install)
	mux.HandleFunc("GET /servers/{id}/install", h.installing)
	mux.HandleFunc("POST /servers/{id}/delete", h.delete)
	return mux
}

type handlers struct {
	panel Panel
	log   *slog.Logger
}

func (h *handlers) create(w http.ResponseWriter, r *http.Request) {
	var cs panel.CreateServer
	if !read(w, r, &cs) {
		return
	}
	srv, err := h.panel.Create(r.Context(), panel.CLI, cs)
	h.done(w, r, answer{ID: srv.ID, Dir: srv.Dir}, err) // both, if only the install was refused
}

func (h *handlers) edit(w http.ResponseWriter, r *http.Request) {
	var e panel.Edit
	if id, ok := pathID(w, r); ok && read(w, r, &e) {
		h.done(w, r, answer{}, h.panel.Edit(r.Context(), panel.CLI, id, e))
	}
}

func (h *handlers) install(w http.ResponseWriter, r *http.Request) {
	if id, ok := pathID(w, r); ok {
		h.done(w, r, answer{}, h.panel.RetryInstall(r.Context(), panel.CLI, id))
	}
}

// installing says whether a server is being installed, and else whether its
// last install failed.
func (h *handlers) installing(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	b, err := h.panel.Backups(r.Context(), panel.CLI, id)
	h.done(w, r, answer{
		Installing: b.Task == nodeapi.TaskInstall,
		Failed:     b.Task == nodeapi.TaskNone && b.Last.Task == nodeapi.TaskInstall && b.Last.Failed,
	}, err)
}

func (h *handlers) delete(w http.ResponseWriter, r *http.Request) {
	var d deletion
	if id, ok := pathID(w, r); ok && read(w, r, &d) {
		h.done(w, r, answer{}, h.panel.Delete(r.Context(), panel.CLI, id, d.Confirm))
	}
}

// done answers a, with why err refused if it is set. A failure's cause goes
// to the log only.
func (h *handlers) done(w http.ResponseWriter, r *http.Request, a answer, err error) {
	if err == nil {
		respond(w, http.StatusOK, a)
		return
	}
	message, ok := panel.Refusal(err)
	status := http.StatusConflict
	if !ok {
		status, message = http.StatusInternalServerError, "internal error: cblstk's log says why"
		h.log.Error("control request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	a.Error = message
	respond(w, status, a)
}

// read reads r's body into v. It answers 400 itself, and reports false, for
// anything it does not know: the CLI may be of another version than cblstk.
func read(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		respond(w, http.StatusBadRequest, answer{Error: "bad request: is the running cblstk of the same version?"})
		return false
	}
	return true
}

// pathID reads a positive server id from the path, or answers 404.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		respond(w, http.StatusNotFound, answer{Error: panel.ErrNotFound.Error()})
		return 0, false
	}
	return id, true
}

func respond(w http.ResponseWriter, status int, a answer) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(a) // the client is gone
}
