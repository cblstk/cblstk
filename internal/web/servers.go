package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// Panel is what the web layer needs from the panel. *panel.Service
// implements it. Every method takes the asking user and decides what they
// may do; the web layer only passes the session's user on.
type Panel interface {
	Servers(ctx context.Context, by panel.Actor) ([]panel.Server, error)
	NewRelease(by panel.Actor) (_ panel.NewRelease, ok bool)
	ChecksReleases(by panel.Actor) (on, ok bool)
	SetReleaseCheck(ctx context.Context, by panel.Actor, on bool) error
	Server(ctx context.Context, by panel.Actor, id int64) (panel.Server, error)
	Start(ctx context.Context, by panel.Actor, id int64) error
	Stop(ctx context.Context, by panel.Actor, id int64) error
	SendCommand(ctx context.Context, by panel.Actor, id int64, cmd string) error
	Console(ctx context.Context, by panel.Actor, id int64) (history []byte, live <-chan []byte, err error)
	Stats(ctx context.Context, by panel.Actor, id int64) (panel.ServerStats, error)
	Backups(ctx context.Context, by panel.Actor, id int64) (nodeapi.Backups, error)
	BackUp(ctx context.Context, by panel.Actor, id int64) error
	OpenBackup(ctx context.Context, by panel.Actor, id int64, name nodeapi.BackupName) (io.ReadCloser, error)
	Restore(ctx context.Context, by panel.Actor, id int64, name nodeapi.BackupName) error
	DeleteBackup(ctx context.Context, by panel.Actor, id int64, name nodeapi.BackupName) error
	SetSettings(ctx context.Context, by panel.Actor, id int64, st panel.ServerSettings) error
	Versions(ctx context.Context, by panel.Actor, l loaders.Loader) ([]string, error)
	FreePort(ctx context.Context, by panel.Actor) (int, error)
	Create(ctx context.Context, by panel.Actor, cs panel.CreateServer) (panel.Server, error)
	Edit(ctx context.Context, by panel.Actor, id int64, e panel.Edit) error
	Upgrades(ctx context.Context, by panel.Actor, id int64) ([]string, error)
	RetryInstall(ctx context.Context, by panel.Actor, id int64) error
	Delete(ctx context.Context, by panel.Actor, id int64, confirm string) error
	Files(ctx context.Context, by panel.Actor, id int64, dir nodeapi.FilePath) (nodeapi.FileList, error)
	Download(ctx context.Context, by panel.Actor, id int64, p nodeapi.FilePath, open nodeapi.FileSink) error
	OpenText(ctx context.Context, by panel.Actor, id int64, p nodeapi.FilePath) (panel.Text, error)
	SaveText(ctx context.Context, by panel.Actor, id int64, p nodeapi.FilePath, t panel.Text) error
	Upload(ctx context.Context, by panel.Actor, id int64, p nodeapi.FilePath, replace bool, content io.Reader) error
	MakeDir(ctx context.Context, by panel.Actor, id int64, p nodeapi.FilePath) error
	MoveFile(ctx context.Context, by panel.Actor, id int64, from, to nodeapi.FilePath) error
	RemoveFile(ctx context.Context, by panel.Actor, id int64, p nodeapi.FilePath) error
	CleanUp(ctx context.Context, by panel.Actor, id int64) error
	Properties(ctx context.Context, by panel.Actor, id int64) (panel.Properties, error)
	SetProperties(ctx context.Context, by panel.Actor, id int64, sum string, values map[string]string) error
	Content(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind) (panel.ContentList, error)
	FindContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, s panel.ContentSearch) (panel.ContentFound, error)
	OfferPack(ctx context.Context, by panel.Actor, version modrinth.ID) (panel.PackOffer, error)
	OfferContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, project, version modrinth.ID) (panel.Offer, error)
	AboutContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, project modrinth.ID) (panel.About, error)
	ContentHistory(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, project modrinth.ID) ([]modrinth.Version, error)
	ContentImage(ctx context.Context, by panel.Actor, id int64, i modrinth.Image) (modrinth.Picture, error)
	InstallContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, project, version modrinth.ID) error
	UpdateContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, files []string) error
	ModpackOf(ctx context.Context, by panel.Actor, id int64) (panel.ServerModpack, error)
	OfferPackUpdate(ctx context.Context, by panel.Actor, id int64, version modrinth.ID) (panel.PackUpdateOffer, error)
	UpdatePack(ctx context.Context, by panel.Actor, id int64, version modrinth.ID, backup bool) error
	Updates(ctx context.Context, by panel.Actor, id int64) ([]panel.Change, error)
	UpdateEverything(ctx context.Context, by panel.Actor, id int64) error
	SwitchContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, files []string, on bool) error
	RemoveContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, files []string) error
	ResourcePack(ctx context.Context, by panel.Actor, id int64) (panel.ResourcePack, error)
	SetResourcePack(ctx context.Context, by panel.Actor, id int64, project, version modrinth.ID, require bool) error
	RemoveResourcePack(ctx context.Context, by panel.Actor, id int64) error
	CheckUpgrade(ctx context.Context, by panel.Actor, id int64, game string) (panel.UpgradeCheck, error)
	AlertTargets(ctx context.Context, by panel.Actor) ([]panel.AlertTarget, error)
	AddAlertTarget(ctx context.Context, by panel.Actor, name string, t alert.Target) error
	RemoveAlertTarget(ctx context.Context, by panel.Actor, id int64) error
	TestAlertTarget(ctx context.Context, by panel.Actor, id int64) error
	FindAlertBot(ctx context.Context, by panel.Actor, token string) (panel.AlertBot, error)
	PushKey(ctx context.Context, by panel.Actor) (string, error)
	AlertBrowsers(ctx context.Context, by panel.Actor) ([]panel.AlertBrowser, error)
	AddAlertBrowser(ctx context.Context, by panel.Actor, name string, b alert.Browser) error
	RemoveAlertBrowser(ctx context.Context, by panel.Actor, id int64) error
	TestAlertBrowser(ctx context.Context, by panel.Actor, id int64) error
	AddAlertChat(ctx context.Context, by panel.Actor, code string) (panel.AlertBot, error)
	Offsite(ctx context.Context, by panel.Actor) (panel.OffsiteTarget, error)
	SetOffsite(ctx context.Context, by panel.Actor, t offsite.Target, passphrase string, keep int) error
	ChangeOffsite(ctx context.Context, by panel.Actor, passphrase string, keep int) error
	RemoveOffsite(ctx context.Context, by panel.Actor) error
	FindOffsiteMachine(ctx context.Context, by panel.Actor, t offsite.Target) (panel.OffsiteMachine, error)
	OffsiteMachine(by panel.Actor, code string) (panel.OffsiteMachine, error)
	ConfirmOffsiteMachine(ctx context.Context, by panel.Actor, code, passphrase string, keep int) error
	SwitchCopying(ctx context.Context, by panel.Actor, id int64, on bool) error
	Copies(ctx context.Context, by panel.Actor, id int64) (panel.Copies, error)
	RestoreCopy(ctx context.Context, by panel.Actor, id int64, name nodeapi.BackupName, passphrase string) error
	DeleteCopy(ctx context.Context, by panel.Actor, id int64, name nodeapi.BackupName) error
	OlderCopies(ctx context.Context, by panel.Actor) ([]panel.Copy, error)
	RestoreOlder(ctx context.Context, by panel.Actor, id int64, file panel.CopyFile, passphrase string) error
	DeleteOlder(ctx context.Context, by panel.Actor, file panel.CopyFile) error
	// Java is about no server, so it takes no user.
	Java(ctx context.Context, game string) (int, error)
	Channel(ctx context.Context, l loaders.Loader, game string) (loaders.Channel, error)
}

// pages serves the server list, server pages, state fragments, actions,
// consoles and changes to who has which role on a server.
type pages struct {
	panel    Panel
	accounts Accounts
	auth     *auth
	log      *slog.Logger
	frame    frame
	recheck  time.Duration // how often an open console checks its session and access
}

func (p *pages) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", p.serverList)
	mux.HandleFunc("POST "+releaseCheckURL, p.setReleaseCheck)
	mux.HandleFunc("GET /servers/states", p.serverStates)
	mux.HandleFunc("GET /servers/new", p.newServer)
	mux.HandleFunc("GET /servers/new/versions", p.newServerVersions)
	mux.HandleFunc("GET "+packsURL, p.serverContent)
	mux.HandleFunc("GET "+packsURL+"/results", p.contentResults)
	mux.HandleFunc("GET "+packsURL+"/offer", p.offerContent)
	mux.HandleFunc("GET "+packsURL+"/image", p.contentImage)
	mux.HandleFunc("POST /servers", p.createServer)
	mux.HandleFunc("GET /servers/{id}", p.serverPage)
	mux.HandleFunc("GET /servers/{id}/state", p.serverState)
	mux.HandleFunc("GET /servers/{id}/stats", p.serverStats)
	mux.HandleFunc("POST /servers/{id}/start", p.action("start", p.panel.Start))
	mux.HandleFunc("POST /servers/{id}/stop", p.action("stop", p.panel.Stop))
	mux.HandleFunc("GET /servers/{id}/console", p.console)
	mux.HandleFunc("POST /servers/{id}/access/grant", p.changeAccess(grantRole))
	mux.HandleFunc("POST /servers/{id}/access/revoke", p.changeAccess(revokeRole))
	mux.HandleFunc("GET /servers/{id}/backups", p.serverBackups)
	mux.HandleFunc("POST /servers/{id}/backups", p.backupAction("back up", backUp))
	mux.HandleFunc("GET /servers/{id}/backups/{name}", p.download)
	mux.HandleFunc("POST /servers/{id}/backups/{name}/restore", p.backupAction("restore", restoreBackup))
	mux.HandleFunc("POST /servers/{id}/backups/{name}/delete", p.backupAction("delete", deleteBackup))
	mux.HandleFunc("POST /servers/{id}/copies/{name}/restore", p.backupAction("restore the copy", restoreCopy))
	mux.HandleFunc("POST /servers/{id}/copies/{name}/delete", p.backupAction("delete the copy", deleteCopy))
	mux.HandleFunc("POST /servers/{id}/settings", p.changeSettings)
	mux.HandleFunc("POST /servers/{id}/offsite", p.switchCopying)
	mux.HandleFunc("POST /servers/{id}/edit", p.editServer)
	mux.HandleFunc("GET /servers/{id}/upgrades", p.serverUpgrades)
	mux.HandleFunc("GET /servers/{id}/upgrades/check", p.checkUpgrade)
	mux.HandleFunc("GET /servers/{id}/install", p.serverInstall)
	mux.HandleFunc("POST /servers/{id}/install", p.retryInstall)
	mux.HandleFunc("POST /servers/{id}/delete", p.deleteServer)
	mux.HandleFunc("GET /servers/{id}/files", p.serverFiles)
	mux.HandleFunc("GET /servers/{id}/files/download", p.downloadFile)
	mux.HandleFunc("GET /servers/{id}/files/edit", p.editFile)
	mux.HandleFunc("POST /servers/{id}/files/edit", p.saveFile)
	mux.HandleFunc("GET /servers/{id}/files/item", p.fileItem)
	mux.HandleFunc("POST /servers/{id}/files/upload", p.uploadFiles)
	mux.HandleFunc("POST /servers/{id}/files/folder", p.makeFolder)
	mux.HandleFunc("POST /servers/{id}/files/move", p.moveFile)
	mux.HandleFunc("POST /servers/{id}/files/remove", p.removeFile)
	mux.HandleFunc("POST /servers/{id}/files/cleanup", p.cleanUpFiles)
	mux.HandleFunc("GET /servers/{id}/properties", p.serverProperties)
	mux.HandleFunc("POST /servers/{id}/properties", p.setProperties)
	mux.HandleFunc("GET /servers/{id}/content", p.serverContent)
	mux.HandleFunc("GET /servers/{id}/content/task", p.contentStatus)
	mux.HandleFunc("GET /servers/{id}/content/results", p.contentResults)
	mux.HandleFunc("GET /servers/{id}/content/offer", p.offerContent)
	mux.HandleFunc("GET /servers/{id}/content/image", p.contentImage)
	mux.HandleFunc("POST /servers/{id}/content/install", p.installContent)
	mux.HandleFunc("POST /servers/{id}/content/update", p.updateContent)
	mux.HandleFunc("GET /servers/{id}/modpack", p.serverModpack)
	mux.HandleFunc("GET /servers/{id}/modpack/task", p.modpackStatus)
	mux.HandleFunc("POST /servers/{id}/modpack", p.updateModpack)
	mux.HandleFunc("GET /servers/{id}/content/updates", p.contentUpdates)
	mux.HandleFunc("POST /servers/{id}/content/updates", p.updateEverything)
	mux.HandleFunc("POST /servers/{id}/content/switch", p.switchContent)
	mux.HandleFunc("POST /servers/{id}/content/remove", p.removeContent)
}

func (p *pages) serverList(w http.ResponseWriter, r *http.Request) {
	list, err := p.panel.Servers(r.Context(), actor(r))
	if err != nil {
		fail(w, r, p.log, err)
		return
	}
	rows := make([]templates.ServerRow, 0, len(list))
	for _, s := range list {
		rows = append(rows, templates.ServerRow{
			Name: s.Name, URL: serverURL(s.ID), StateLabel: string(s.State),
			StateClass: stateClass(s.State), MemMB: s.MemLimitMB, Port: s.Port,
		})
	}
	page := templates.ServerListPage{Rows: rows, CanCreate: actor(r).Admin}
	if n, ok := p.panel.NewRelease(actor(r)); ok {
		page.NewRelease = newReleaseView(n)
	}
	if on, ok := p.panel.ChecksReleases(actor(r)); ok {
		page.ReleaseCheck = releaseCheckView(on)
	}
	p.frame.page(w, r, http.StatusOK, templates.ServerList(page))
}

func newReleaseView(n panel.NewRelease) *templates.NewReleaseView {
	return &templates.NewReleaseView{
		Text:     fmt.Sprintf("cblstk %s is out. This is %s.", n.Latest, n.Running),
		Page:     templates.Link{Label: "What is new", URL: n.Latest.Page()},
		Commands: n.Commands,
	}
}

const (
	releaseCheckURL = "/release-check"
	fieldOn         = "on"
)

func releaseCheckView(on bool) *templates.SwitchView {
	v := &templates.SwitchView{URL: releaseCheckURL, Field: fieldOn, Value: strconv.FormatBool(!on)}
	if on {
		v.Text, v.Button, v.Icon = "cblstk asks GitHub once a day if a new version is out.", "Turn off", templates.IconOff
	} else {
		v.Text, v.Button, v.Icon = "cblstk doesn't look for new versions.", "Turn on", templates.IconOn
	}
	return v
}

// setReleaseCheck turns the check for new releases on or off, as the form on
// the start page says.
func (p *pages) setReleaseCheck(w http.ResponseWriter, r *http.Request) {
	if !readForm(w, r) {
		return
	}
	on, err := strconv.ParseBool(r.PostForm.Get(fieldOn))
	if err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if err := p.panel.SetReleaseCheck(r.Context(), actor(r), on); err != nil {
		fail(w, r, p.log, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (p *pages) serverPage(w http.ResponseWriter, r *http.Request) {
	if srv, ok := p.server(w, r); ok {
		p.renderServer(w, r, http.StatusOK, srv, pageNotes{})
	}
}

// pageNotes are what the last change on a server page did, or why it
// failed, for the section it changed.
type pageNotes struct {
	edit     editNote
	access   templates.AccessView
	backups  backupNote
	settings templates.SettingsView
	deletion string // why the server was not deleted
}

// renderServer writes srv's page with status. Operators and better also
// get its backups section, owners and admins its own, settings and access
// sections, each with its notes.
func (p *pages) renderServer(w http.ResponseWriter, r *http.Request, status int, srv panel.Server, notes pageNotes) {
	by := actor(r)
	page := templates.ServerPage{
		Name: srv.Name, Software: softwareLabel(srv.Software), MemMB: srv.MemLimitMB, Port: srv.Port,
		State: stateView(by, srv, ""), Stats: p.stats(r, srv), ConsoleURL: serverURL(srv.ID) + "/console",
		CanCommand: panel.Can(by, srv.Role, panel.RoleOperator),
	}
	if by.Admin {
		page.Dir = srv.Dir // a path on the panel's machine
		page.Delete = &templates.DeleteView{URL: serverURL(srv.ID) + "/delete", Name: srv.Name, Error: notes.deletion}
	}
	if panel.Can(by, srv.Role, panel.RoleOperator) {
		backups := p.backups(r, srv, notes.backups)
		page.Backups = &backups
	}
	if panel.Can(by, srv.Role, panel.RoleOwner) && !p.ownerSections(w, r, srv, notes, &page) {
		return
	}
	p.frame.page(w, r, status, templates.Server(page))
}

// ownerSections adds to page what only srv's owners and admins see, each
// section with its notes. It answers a failure itself, with ok false.
func (p *pages) ownerSections(w http.ResponseWriter, r *http.Request, srv panel.Server, notes pageNotes, page *templates.ServerPage) (ok bool) {
	by := actor(r)
	page.FilesURL, page.PropsURL = serverURL(srv.ID)+"/files", propertiesURL(srv.ID)
	if first := firstKind(srv.Software.Loader); first != "" {
		page.Content = templates.Link{Label: kindLabels[first], URL: contentURL(srv.ID, "", first, nil)}
	}
	if srv.Pack != "" {
		page.ModpackURL = modpackURL(srv.ID)
	}
	edit := p.editView(r, srv, notes.edit)
	if r.URL.Query().Get("upgrade") == "show" && edit.UpgradeURL != "" {
		upgrade, ok := p.openUpgrade(w, r, srv)
		if !ok {
			return false
		}
		edit.Upgrade = &upgrade
	}
	settings := settingsView(srv, notes.settings)
	if page.Backups != nil && page.Backups.Offsite {
		settings.Copying = copyingView(srv)
	}
	page.Edit, page.Settings = &edit, &settings
	grants, err := p.accounts.Roles(r.Context(), by, srv.ID)
	if err != nil {
		fail(w, r, p.log, err)
		return false
	}
	access := accessView(by, srv.ID, grants, notes.access)
	page.Access = &access
	return true
}

// stateEvent is the htmx event that tells a server page its server's state
// changed: blocks that depend on the state, such as the backups, listen for
// it and fetch a fresh copy.
const stateEvent = "server-state"

// serverState answers the state block's poll, which names the state the
// page shows: if the server is in another, the answer fires stateEvent.
func (p *pages) serverState(w http.ResponseWriter, r *http.Request) {
	if srv, ok := p.server(w, r); ok {
		if r.URL.Query().Get("shown") != string(srv.State) {
			w.Header().Set("HX-Trigger", stateEvent)
		}
		p.render(w, r, templates.State(stateView(actor(r), srv, "")))
	}
}

// action runs act on the server in the path. htmx gets the new state block,
// with the failure if act failed, and fires stateEvent; a plain form post
// is redirected back to the server page.
func (p *pages) action(verb string, act func(context.Context, panel.Actor, int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		by := actor(r)
		err := act(r.Context(), by, id)
		if refused(w, r, err) {
			return
		}
		message := ""
		if err != nil {
			p.log.Warn("server action failed", "action", verb, "server_id", id, "err", err)
			message = actionError(by, verb, err)
		}
		if r.Header.Get("HX-Request") != "true" {
			http.Redirect(w, r, serverURL(id), http.StatusSeeOther)
			return
		}
		srv, err := p.panel.Server(r.Context(), by, id)
		if err != nil {
			fail(w, r, p.log, err)
			return
		}
		w.Header().Set("HX-Trigger", stateEvent)
		p.render(w, r, templates.State(stateView(by, srv, message)))
	}
}

// actionError tells the user why an action failed. Only admins get the
// cause, which can name paths on the panel's machine; the log has it too.
func actionError(by panel.Actor, verb string, err error) string {
	if by.Admin {
		return fmt.Sprintf("Could not %s: %v", verb, err)
	}
	for _, e := range actionErrors {
		if errors.Is(err, e.err) {
			return "Could not " + verb + ": " + e.message
		}
	}
	return "Could not " + verb + ": internal error."
}

// actionErrors are the node's refusals a user can act on, and what they
// are told.
var actionErrors = []struct {
	err     error
	message string
}{
	{nodeapi.ErrInvalidTransition, "not possible in its current state."},
	{nodeapi.ErrBusy, "the server is busy: try again in a minute."},
	{nodeapi.ErrRunning, "the server is running: stop it first."},
	{nodeapi.ErrNoBackup, "that backup is gone."},
	{offsite.ErrNotFound, "that copy is gone."},
	{panel.ErrNoOffsite, "no storage is set up for off-site backups."},
	{panel.ErrStorage, "the off-site storage can't be used: cblstk's log says why."},
}

// server loads the server in the path, answering 404 or 500 itself when it
// cannot.
func (p *pages) server(w http.ResponseWriter, r *http.Request) (panel.Server, bool) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return panel.Server{}, false
	}
	srv, err := p.panel.Server(r.Context(), actor(r), id)
	if err != nil {
		fail(w, r, p.log, err)
		return panel.Server{}, false
	}
	return srv, true
}

// actor is who sent r: the user of the session require put in its
// context. Without one it is the zero Actor, who may see nothing.
func actor(r *http.Request) panel.Actor {
	s, _ := sessionFrom(r.Context())
	return s.Actor()
}

// fail answers the panel's refusals (see refused) and 500 otherwise.
func fail(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	if !refused(w, r, err) {
		internalError(w, r, log, err)
	}
}

// refused answers 404 for a server that is missing or that the user has no
// role on, or for a user that is missing, and 403 for an action the user
// may not take, reporting whether err was such a refusal.
func refused(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, panel.ErrNotFound), errors.Is(err, panel.ErrUserNotFound):
		http.NotFound(w, r)
	case errors.Is(err, panel.ErrForbidden):
		http.Error(w, "forbidden", http.StatusForbidden)
	default:
		return false
	}
	return true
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

// maxForm caps the body of a form.
const maxForm = 4 << 10

// readForm parses r's form into r.PostForm. It answers 400 itself, and
// reports false, when the form is broken or too big.
func readForm(w http.ResponseWriter, r *http.Request) bool { return readFormOf(w, r, maxForm) }

// readFormOf is readForm for a form of at most limit bytes.
func readFormOf(w http.ResponseWriter, r *http.Request, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return false
	}
	return true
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

// stateView is srv's state block for by. Start and Stop are shown to
// operators and better, and enabled exactly when the lifecycle allows them.
// Its poll names the state it shows (see serverState).
func stateView(by panel.Actor, srv panel.Server, errMessage string) templates.StateView {
	base := serverURL(srv.ID)
	_, startErr := nodeapi.Transition(srv.State, nodeapi.EventStart)
	_, stopErr := nodeapi.Transition(srv.State, nodeapi.EventStop)
	return templates.StateView{
		Label: string(srv.State), Class: stateClass(srv.State),
		StateURL: base + "/state?" + url.Values{"shown": {string(srv.State)}}.Encode(), StartURL: base + "/start", StopURL: base + "/stop",
		Control:  panel.Can(by, srv.Role, panel.RoleOperator),
		CanStart: startErr == nil, CanStop: stopErr == nil, Error: errMessage,
	}
}
