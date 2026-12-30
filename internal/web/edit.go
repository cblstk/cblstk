package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// editNote is what the last change to a server did, or why it was refused
// and what was typed.
type editNote struct {
	notice   string
	problems []string
	form     url.Values // of the change
	typed    url.Values // form, if it was refused
	install  string     // why installing again was refused
}

// editServer changes what the form has a field for of the server in the
// path, and writes the page of its settings with what it did. What the panel refuses
// comes back as typed, with every problem; anyone who may not make the
// change gets a bare 403 or 404.
func (p *pages) editServer(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	status, note := http.StatusOK, editNote{notice: "Saved.", form: r.PostForm}
	if err := p.panel.Edit(r.Context(), actor(r), id, parseEdit(r.PostForm)); err != nil {
		var problems []string
		if status, problems = serverError(err); status == 0 {
			fail(w, r, p.log, err)
			return
		}
		p.log.Warn("edit a server", "server_id", id, "err", err)
		note = editNote{problems: problems, form: r.PostForm, typed: r.PostForm}
	}
	if srv, ok := p.server(w, r); ok {
		p.renderSettings(w, r, status, srv, note, settingsNote{})
	}
}

// parseEdit reads the changes in form: each form on the page has only the
// fields it changes.
func parseEdit(form url.Values) panel.Edit {
	e := panel.Edit{AcceptUnstable: form.Get(fieldUnstable) == "yes"}
	if form.Has(fieldName) {
		e.Name = new(strings.TrimSpace(form.Get(fieldName)))
	}
	if form.Has(fieldVersion) {
		e.Game = new(form.Get(fieldVersion))
	}
	if form.Has(fieldJava) {
		e.JavaPath = new(strings.TrimSpace(form.Get(fieldJava)))
	}
	if form.Has(fieldJavaArgs) {
		e.JavaArgs = new(strings.Fields(form.Get(fieldJavaArgs)))
	}
	if form.Has(fieldPort) {
		e.Port = new(formInt(form, fieldPort))
	}
	if form.Has(fieldMemory) {
		e.MemLimitMB = new(formInt(form, fieldMemory))
	}
	return e
}

// editView is srv's section for its owners, and for admins the machine's
// values too, with what note says.
func (p *pages) editView(r *http.Request, srv panel.Server, note editNote) templates.EditView {
	base := serverURL(srv.ID)
	stored := url.Values{
		fieldName: {srv.Name}, fieldJava: {srv.JavaPath}, fieldJavaArgs: {strings.Join(srv.JavaArgs, " ")},
		fieldMemory: {strconv.Itoa(srv.MemLimitMB)}, fieldPort: {strconv.Itoa(srv.Port)},
	}
	value := func(field string) string {
		if note.typed.Has(field) {
			return note.typed.Get(field)
		}
		return stored.Get(field)
	}
	v := templates.EditView{URL: base + "/edit", Name: value(fieldName)}
	if actor(r).Admin {
		machine := machineView(value)
		v.Machine = &machine
	}
	if srv.Software.Loader != "" {
		install := p.install(r, srv, note.install)
		v.Software, v.Install = softwareLabel(srv.Software), &install
		v.UpgradeURL, v.UpgradePageURL = base+"/upgrades", upgradePageURL(srv.ID)
	}
	*noteOf(&v, note.form) = templates.Note{Notice: note.notice, Problems: note.problems}
	return v
}

// noteOf is what v says of a change made with form, in the box that has that form.
// A form that this user has no box for is spoken of in the first one, never nowhere.
func noteOf(v *templates.EditView, form url.Values) *templates.Note {
	switch {
	case v.Install != nil && form.Has(fieldVersion):
		return &v.SoftwareNote
	case v.Machine != nil && (form.Has(fieldMemory) || form.Has(fieldPort) || form.Has(fieldJava)):
		return &v.MachineNote
	}
	return &v.NameNote
}

// upgradePageURL is the page of server id's settings with the form of an upgrade
// open.
func upgradePageURL(id int64) string { return serverURL(id) + "/settings?upgrade=show" }

// machineView is the fields only admins fill in, with the values value has.
func machineView(value func(field string) string) templates.MachineView {
	return templates.MachineView{
		Memory: templates.SettingField{Value: value(fieldMemory), Min: strconv.Itoa(panel.MinMemMB), Max: strconv.Itoa(panel.MaxMemMB)},
		Port:   templates.SettingField{Value: value(fieldPort), Min: "1", Max: "65535"},
		Java:   value(fieldJava), JavaArgs: value(fieldJavaArgs),
	}
}

// serverUpgrades writes the upgrade form of the server in the path.
func (p *pages) serverUpgrades(w http.ResponseWriter, r *http.Request) {
	srv, ok := p.server(w, r)
	if !ok {
		return
	}
	if v, ok := p.upgrade(w, r, srv); ok {
		p.render(w, r, templates.Upgrade(v))
	}
}

// upgrade is srv's upgrade form, with the version in the query chosen, or
// the newest. It answers itself, with ok false, a user who may not upgrade.
func (p *pages) upgrade(w http.ResponseWriter, r *http.Request, srv panel.Server) (v templates.UpgradeView, ok bool) {
	list, err := p.panel.Upgrades(r.Context(), actor(r), srv.ID)
	if refused(w, r, err) {
		return v, false
	}
	base := serverURL(srv.ID)
	return templates.UpgradeView{
		URL:      base + "/edit",
		Check:    pendingCheck(srv.ID),
		Software: p.versionsView(r, srv.Software.Loader, base+"/upgrades", list, err, r.URL.Query().Get(fieldVersion)),
	}, true
}

// openUpgrade is upgrade with the check of the chosen version in it, for a
// page without JavaScript to ask for that.
func (p *pages) openUpgrade(w http.ResponseWriter, r *http.Request, srv panel.Server) (v templates.UpgradeView, ok bool) {
	if v, ok = p.upgrade(w, r, srv); !ok {
		return v, false
	}
	if game := chosen(v.Software.Versions); game != "" {
		c, err := p.panel.CheckUpgrade(r.Context(), actor(r), srv.ID, game)
		v.Check = p.upgradeCheck(srv, game, c, err)
	}
	return v, true
}

// serverInstall writes the install block of the server in the path.
func (p *pages) serverInstall(w http.ResponseWriter, r *http.Request) {
	srv, ok := p.server(w, r)
	if !ok {
		return
	}
	// The block says nothing secret, but the panel answers operators only.
	if !panel.Can(actor(r), srv.Role, panel.RoleOperator) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	p.renderInstall(w, r, srv, "")
}

// renderInstall writes srv's install block as the page that asks for it has it.
func (p *pages) renderInstall(w http.ResponseWriter, r *http.Request, srv panel.Server, refusal string) {
	v := p.install(r, srv, refusal)
	if fromOverview(r) {
		v = onOverview(v)
	}
	p.render(w, r, templates.Install(v)) // 200 also for a refusal, or htmx would drop it
}

// fromOverview reports whether the install block that sent r is on the first page.
func fromOverview(r *http.Request) bool { return r.URL.Query().Get("on") == "overview" }

// onOverview is v for the first page: it speaks only of an install that runs or
// failed. The settings always have the button to install again.
func onOverview(v templates.InstallView) templates.InstallView {
	v.URL += "?on=overview"
	if v.Task == "" && v.Failed == "" && v.Error == "" {
		v.Retry, v.Hidden = "", true
	}
	return v
}

// retryInstall installs the software of the server in the path again, and
// answers with the install block (htmx) or the page it is on.
func (p *pages) retryInstall(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	status, note := http.StatusOK, editNote{}
	if err := p.panel.RetryInstall(r.Context(), actor(r), id); err != nil {
		var problems []string
		if status, problems = serverError(err); status == 0 {
			fail(w, r, p.log, err)
			return
		}
		p.log.Warn("install a server again", "server_id", id, "err", err)
		note.install = strings.Join(problems, " ")
	}
	srv, ok := p.server(w, r)
	if !ok {
		return
	}
	switch {
	case r.Header.Get("HX-Request") == "true":
		p.renderInstall(w, r, srv, note.install)
	case fromOverview(r):
		p.renderOverview(w, r, status, srv, note.install)
	default:
		p.renderSettings(w, r, status, srv, note, settingsNote{})
	}
}

// install reads srv's install block, with why the last try was refused.
func (p *pages) install(r *http.Request, srv panel.Server, refusal string) templates.InstallView {
	b, err := p.panel.Backups(r.Context(), actor(r), srv.ID)
	if err != nil {
		p.log.Warn("install status", "server_id", srv.ID, "err", err)
	}
	v := installView(actor(r), srv, b)
	v.Error = refusal
	return v
}

// installView is srv's install block for by, from the node's task and how
// its last one ended. Owners may install again while nothing uses the
// server's files, even after an install that went well: cblstk forgets a
// failure when it restarts.
func installView(by panel.Actor, srv panel.Server, b nodeapi.Backups) templates.InstallView {
	v := templates.InstallView{URL: serverURL(srv.ID) + "/install", Refresh: stateEvent + " from:body"}
	if b.Task != nodeapi.TaskNone {
		v.Refresh = "every 2s, " + v.Refresh
		if b.Task == nodeapi.TaskInstall {
			v.Task = "Installing " + softwareLabel(srv.Software) + "..."
		}
		return v
	}
	again := "Install again"
	if b.Last.Task == nodeapi.TaskInstall && b.Last.Failed {
		v.Failed = "Install failed, at " + b.Last.At.UTC().Format(endedLabel) + "."
		again = "Retry"
	}
	if panel.Can(by, srv.Role, panel.RoleOwner) && (srv.State == nodeapi.StateStopped || srv.State == nodeapi.StateCrashed) {
		v.Retry = again
	}
	return v
}

// softwareLabel names what cblstk installed for a server, "" for a jar of
// the server's own.
func softwareLabel(s loaders.Pinned) string {
	if s.Loader == "" {
		return ""
	}
	label := loaderLabels[s.Loader] + " " + s.Game
	if s.Build != "" {
		label += " (build " + s.Build + ")"
	}
	return label
}
