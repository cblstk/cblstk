package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// The new server form's fields.
const (
	fieldName     = "name"
	fieldLoader   = "loader"
	fieldVersion  = "version"
	fieldMemory   = "memory"
	fieldPort     = "port"
	fieldJava     = "java"
	fieldJavaArgs = "java_args"
	fieldOwner    = "owner"
	fieldEULA     = "eula"
	fieldUnstable = "unstable"
)

// defaultMemMB is the memory the form suggests for a new server.
const defaultMemMB = 4096

// loaderLabels are the loaders' names as they write them.
var loaderLabels = map[loaders.Loader]string{
	loaders.Vanilla: "Vanilla", loaders.Fabric: "Fabric", loaders.Paper: "Paper",
	loaders.Forge: "Forge", loaders.NeoForge: "NeoForge",
}

// newServer writes the form for a new server, for the loader in the query,
// or Vanilla. Like the panel, it answers admins only.
func (p *pages) newServer(w http.ResponseWriter, r *http.Request) {
	loader := loaders.Vanilla
	if raw := r.URL.Query().Get(fieldLoader); raw != "" {
		var err error
		if loader, err = loaders.ParseLoader(raw); err != nil {
			http.Error(w, "unknown loader", http.StatusBadRequest)
			return
		}
	}
	port, err := p.panel.FreePort(r.Context(), actor(r))
	if err != nil {
		fail(w, r, p.log, err)
		return
	}
	p.renderNewServer(w, r, http.StatusOK, loader, url.Values{
		fieldMemory: {strconv.Itoa(defaultMemMB)}, fieldPort: {strconv.Itoa(port)}, fieldJava: {"java"},
	}, nil)
}

// newServerVersions writes the part of the form that depends on the loader
// and the version chosen in it.
func (p *pages) newServerVersions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	loader, err := loaders.ParseLoader(q.Get(fieldLoader))
	if err != nil {
		http.Error(w, "unknown loader", http.StatusBadRequest)
		return
	}
	if v, ok := p.software(w, r, loader, q.Get(fieldVersion)); ok {
		p.render(w, r, templates.Software(v))
	}
}

// createServer creates the server the form describes and goes to its page.
// What the panel refuses comes back as typed, with every problem.
func (p *pages) createServer(w http.ResponseWriter, r *http.Request) {
	if !readForm(w, r) {
		return
	}
	form := r.PostForm
	loader, err := loaders.ParseLoader(form.Get(fieldLoader))
	if err != nil {
		http.Error(w, "unknown loader", http.StatusBadRequest)
		return
	}
	srv, err := p.panel.Create(r.Context(), actor(r), panel.CreateServer{
		Name: form.Get(fieldName), Loader: loader, Game: form.Get(fieldVersion),
		JavaPath: strings.TrimSpace(form.Get(fieldJava)), JavaArgs: strings.Fields(form.Get(fieldJavaArgs)),
		Port: formInt(form, fieldPort), MemLimitMB: formInt(form, fieldMemory),
		Owner: strings.TrimSpace(form.Get(fieldOwner)), AcceptEULA: form.Get(fieldEULA) == "yes",
		AcceptUnstable: form.Get(fieldUnstable) == "yes",
	})
	if srv.ID != 0 {
		if err != nil { // its page offers to install it again
			p.log.Warn("install a new server", "server_id", srv.ID, "err", err)
		}
		http.Redirect(w, r, serverURL(srv.ID), http.StatusSeeOther)
		return
	}
	status, problems := serverError(err)
	if status == 0 {
		fail(w, r, p.log, err)
		return
	}
	p.log.Warn("create a server", "err", err)
	p.renderNewServer(w, r, status, loader, form, problems)
}

// formInt reads a whole number from form, or -1, which the panel refuses
// for every number a server has.
func formInt(form url.Values, field string) int {
	n, err := strconv.Atoi(strings.TrimSpace(form.Get(field)))
	if err != nil {
		return -1
	}
	return n
}

// serverErrors are the panel's refusals of a new or changed server, and
// the status each calls for.
var serverErrors = []struct {
	err     error
	status  int
	message string
}{
	{panel.ErrEULA, http.StatusBadRequest, "Accept the Minecraft EULA to create a server."},
	{loaders.ErrNoBuild, http.StatusBadRequest, "The loader has no build for that Minecraft version. Pick another version."},
	{panel.ErrUnstable, http.StatusBadRequest, "That version has no stable build yet. Tick the box under it to install an unstable one, or pick another version."},
	{panel.ErrUserNotFound, http.StatusBadRequest, "No user has that name."},
	{panel.ErrNameTaken, http.StatusConflict, ""},
	{panel.ErrPortTaken, http.StatusConflict, ""},
	{panel.ErrDirTaken, http.StatusConflict, ""},
	{panel.ErrNotConfirmed, http.StatusBadRequest, "Type the server's name to delete it."},
	{panel.ErrNotStopped, http.StatusConflict, "Stop the server first."},
	{panel.ErrNotNewer, http.StatusConflict, "That is not newer than what the server has."},
	{panel.ErrOwnJar, http.StatusConflict, "The server has a jar of its own, which cblstk can't upgrade."},
	{nodeapi.ErrBusy, http.StatusConflict, "The server is busy: try again in a minute."},
	{panel.ErrSource, http.StatusBadGateway, "The loader's site can't be read right now. Try again in a few minutes."},
}

// serverError is the status and the problems to show for err; status 0 if
// err is not a refusal the user can act on. Without a message here, the
// panel's own is shown: it names the other server.
func serverError(err error) (int, []string) {
	if pe, ok := errors.AsType[*panel.ProblemsError](err); ok {
		return http.StatusBadRequest, pe.Problems
	}
	for _, e := range serverErrors {
		if !errors.Is(err, e.err) {
			continue
		}
		message := e.message
		if message == "" {
			message, _ = panel.Refusal(err)
		}
		return e.status, []string{message}
	}
	return 0, nil
}

// renderNewServer writes the form with the values in form.
func (p *pages) renderNewServer(w http.ResponseWriter, r *http.Request, status int, loader loaders.Loader, form url.Values, problems []string) {
	software, ok := p.software(w, r, loader, form.Get(fieldVersion))
	if !ok {
		return
	}
	software.Accepted = form.Get(fieldUnstable) == "yes"
	page := templates.NewServerPage{
		Software: software, Problems: problems,
		Name: form.Get(fieldName), Owner: form.Get(fieldOwner), EULA: form.Get(fieldEULA) == "yes",
		Machine: machineView(form.Get),
	}
	for _, l := range loaders.All() {
		page.Loaders = append(page.Loaders, templates.Option{Value: string(l), Label: loaderLabels[l], Selected: l == loader})
	}
	render(w, r, p.log, status, templates.NewServer(page))
}

// software is the versions of loader to choose from, with version chosen if
// it is one of them, else the newest. It answers itself, with ok false, a
// user who may not ask.
func (p *pages) software(w http.ResponseWriter, r *http.Request, loader loaders.Loader, version string) (v templates.SoftwareView, ok bool) {
	list, err := p.panel.Versions(r.Context(), actor(r), loader)
	if refused(w, r, err) {
		return v, false
	}
	return p.versionsView(r, loader, "/servers/new/versions", list, err, version), true
}

// versionsView is a choice of list, versions of loader, or err's place in
// it. url answers with a fresh one.
func (p *pages) versionsView(r *http.Request, loader loaders.Loader, url string, list []string, err error, version string) templates.SoftwareView {
	v := templates.SoftwareView{Loader: string(loader), URL: url}
	if err != nil || len(list) == 0 {
		p.log.Warn("list versions", "loader", loader, "err", err)
		v.Error = "The versions of " + loaderLabels[loader] + " can't be read right now. Try again in a few minutes."
		return v
	}
	if !slices.Contains(list, version) {
		version = list[0]
	}
	v.Versions = options(list, version)
	v.Java, v.Unstable = p.needsJava(r, version), p.unstable(r, loader, version)
	return v
}

// options are values to choose from, each its own label.
func options(values []string, selected string) []templates.Option {
	list := make([]templates.Option, 0, len(values))
	for _, v := range values {
		list = append(list, templates.Option{Value: v, Label: v, Selected: v == selected})
	}
	return list
}

// chosen is the value of list that is selected, "" if none is.
func chosen(list []templates.Option) string {
	for _, o := range list {
		if o.Selected {
			return o.Value
		}
	}
	return ""
}

// needsJava says which Java a Minecraft version needs, or "" if that is not
// known: it is a hint, so a failure is only logged.
func (p *pages) needsJava(r *http.Request, version string) string {
	major, err := p.panel.Java(r.Context(), version)
	if err != nil {
		p.log.Warn("look up the Java version", "version", version, "err", err)
	}
	if err != nil || major == 0 {
		return ""
	}
	return "Needs Java " + strconv.Itoa(major) + " or newer."
}

// unstable warns that loader has no stable build for a Minecraft version, ""
// if it has one. If that is not known it only goes to the log: the panel
// asks again before it installs anything.
func (p *pages) unstable(r *http.Request, loader loaders.Loader, version string) string {
	channel, err := p.panel.Channel(r.Context(), loader, version)
	if err != nil {
		p.log.Warn("look up how finished a build is", "loader", loader, "version", version, "err", err)
		return ""
	}
	switch label := loaderLabels[loader]; channel {
	case loaders.Stable:
		return ""
	case loaders.Unrecommended:
		return label + " recommends no build for " + version + " yet, so this is its latest. It may have more bugs than a recommended one."
	default:
		return label + " has only " + string(channel) + " builds for " + version + " so far. They can crash, or damage the world: keep backups."
	}
}
