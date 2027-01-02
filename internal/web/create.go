package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// newServerURL is the form for a new server.
const newServerURL = "/servers/new"

// The new server form's fields.
const (
	fieldPack     = "pack" // the version of a modpack, in place of a loader and a version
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

// base is what a new server is made of: a version of a modpack, or without
// one a loader.
type base struct {
	pack   modrinth.ID
	loader loaders.Loader
}

// readBase reads the base in form. It answers one that can't be itself, with
// ok false.
func readBase(w http.ResponseWriter, r *http.Request, form url.Values) (b base, ok bool) {
	var err error
	if raw := form.Get(fieldPack); raw != "" {
		if b.pack, err = modrinth.ParseID(raw); err != nil {
			refuse(w, r, http.StatusBadRequest, "not a modpack")
		}
		return b, err == nil
	}
	if b.loader, err = loaders.ParseLoader(form.Get(fieldLoader)); err != nil {
		refuse(w, r, http.StatusBadRequest, "unknown loader")
	}
	return b, err == nil
}

// newServer writes the form for a new server, of the modpack or for the
// loader in the query, or Vanilla. Like the panel, it answers admins only.
func (p *pages) newServer(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get(fieldLoader) == "" {
		q.Set(fieldLoader, string(loaders.Vanilla))
	}
	b, ok := readBase(w, r, q)
	if !ok {
		return
	}
	port, err := p.panel.FreePort(r.Context(), actor(r))
	if err != nil {
		fail(w, r, p.log, err)
		return
	}
	p.renderNewServer(w, r, http.StatusOK, b, url.Values{
		fieldMemory: {strconv.Itoa(defaultMemMB)}, fieldPort: {strconv.Itoa(port)}, fieldJava: {"java"},
	}, nil)
}

// newServerVersions writes the part of the form that depends on the loader
// and the version chosen in it.
func (p *pages) newServerVersions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	loader, err := loaders.ParseLoader(q.Get(fieldLoader))
	if err != nil {
		refuse(w, r, http.StatusBadRequest, "unknown loader")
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
	b, ok := readBase(w, r, form)
	if !ok {
		return
	}
	srv, err := p.panel.Create(r.Context(), actor(r), panel.CreateServer{
		Name: form.Get(fieldName), Pack: b.pack, Loader: b.loader, Game: form.Get(fieldVersion),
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
	p.renderNewServer(w, r, status, b, form, problems)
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
	{modrinth.ErrInvalidPack, http.StatusBadRequest, ""},
	{modrinth.ErrNotFound, http.StatusBadRequest, "Modrinth doesn't have that modpack any more."},
	{panel.ErrModrinth, http.StatusBadGateway, "Modrinth can't be read right now. Try again in a few minutes."},
	{panel.ErrPackPending, http.StatusConflict, "Start the server once before you upgrade it: only then all of its modpack is there."},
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

// renderNewServer writes the form for a server made of b, with the values in
// form.
func (p *pages) renderNewServer(w http.ResponseWriter, r *http.Request, status int, b base, form url.Values, problems []string) {
	page := templates.NewServerPage{
		PacksURL: packsURL, Problems: problems,
		Name: form.Get(fieldName), Owner: form.Get(fieldOwner), EULA: form.Get(fieldEULA) == "yes",
		Machine: machineView(form.Get),
	}
	if b.pack != "" {
		pack, packStatus, problems, err := p.packView(r, b.pack)
		if err != nil {
			fail(w, r, p.log, err)
			return
		}
		page.Pack = pack
		if len(page.Problems) == 0 && len(problems) > 0 {
			status, page.Problems = packStatus, problems
		}
		p.frame.page(w, r, status, templates.NewServer(page))
		return
	}
	software, ok := p.software(w, r, b.loader, form.Get(fieldVersion))
	if !ok {
		return
	}
	software.Accepted = form.Get(fieldUnstable) == "yes"
	page.Software = software
	for _, l := range loaders.All() {
		page.Loaders = append(page.Loaders, templates.Option{Value: string(l), Label: loaderLabels[l], Selected: l == b.loader})
	}
	p.frame.page(w, r, status, templates.NewServer(page))
}

// packView says what a server made of version runs. If that can't be, the
// view has only the version, and problems say why, with the status that
// calls for. err is any other failure.
func (p *pages) packView(r *http.Request, version modrinth.ID) (v *templates.NewPackView, status int, problems []string, err error) {
	v = &templates.NewPackView{Version: string(version)}
	o, err := p.panel.OfferPack(r.Context(), actor(r), version)
	if err != nil {
		if status, problems = serverError(err); status == 0 {
			return nil, 0, nil, err
		}
		p.log.Warn("look up a modpack", "version", version, "err", err)
		return v, status, problems, nil
	}
	a := contentAsk{kind: modrinth.Modpack}
	v.Pack = templates.Link{
		Label: o.Project.Title + " " + versionLabel(o.Version), URL: a.projectURL(o.Project.ID, url.Values{fieldVersion: {string(version)}}),
	}
	v.Icon, v.Software = a.imageURL(o.Project.Icon), softwareLabel(o.Software)
	v.Java = p.needsJava(r, o.Software.Game)
	return v, 0, nil, nil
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
