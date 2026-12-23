package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// The content forms' fields, and the query's.
const (
	fieldKind    = "kind"
	fieldQuery   = "q"
	fieldPage    = "page"
	fieldProject = "project"
	fieldRequire = "require"
)

const (
	// maxContentForm caps the form that names files: a server's folder of
	// them, percent-encoded.
	maxContentForm = 256 << 10
	// maxResultPage is the last page of a search: nobody reads that far.
	maxResultPage = 500
	// maxGame is longer than any Minecraft version.
	maxGame = 64
	// contentEvent is the htmx event that tells a content page that a task
	// has ended, so that it lists the files again.
	contentEvent = "content-changed"
)

// kindLabels name the kinds of content, as a server's page of it does.
var kindLabels = map[modrinth.Kind]string{
	modrinth.Mod: "Mods", modrinth.Plugin: "Plugins", modrinth.DataPack: "Data packs", modrinth.ResourcePack: "Resource pack",
}

// noContent says that a server has nothing of a kind.
var noContent = map[modrinth.Kind]string{
	modrinth.Mod: "No mods yet.", modrinth.Plugin: "No plugins yet.", modrinth.DataPack: "No data packs yet.",
	modrinth.ResourcePack: "Players are asked for no resource pack.",
}

// sideLabels say who needs content. One that says nothing has none.
var sideLabels = map[modrinth.Side]string{
	modrinth.SideServer: "server only", modrinth.SideAny: "server only, players may have it too",
	modrinth.SidePlayers: "mostly for players", modrinth.SideBoth: "players need it too",
}

// contentURL is the address of a page about server id's content of kind k.
func contentURL(id int64, page string, k modrinth.Kind, more url.Values) string {
	q := url.Values{fieldKind: {string(k)}}
	for name, v := range more {
		q[name] = v
	}
	return serverURL(id) + "/content" + page + "?" + q.Encode()
}

// contentAsk is a request about a server's content, from its owner.
type contentAsk struct {
	srv  panel.Server
	kind modrinth.Kind
	form url.Values // the form, or the query of a page
}

// askContent reads a request about the content of the server in the path. A
// page that names no kind is about the first. It answers itself, with ok
// false, whoever may not ask, and a kind the server does not take.
func (p *pages) askContent(w http.ResponseWriter, r *http.Request) (a contentAsk, ok bool) {
	if a.srv, ok = p.owned(w, r); !ok {
		return a, false
	}
	loader := a.srv.Software.Loader
	name := ""
	if r.Method == http.MethodPost {
		if !readFormOf(w, r, maxContentForm) {
			return a, false
		}
		a.form = r.PostForm
	} else {
		a.form = r.URL.Query()
		name = string(firstKind(loader))
	}
	if a.form.Has(fieldKind) {
		name = a.form.Get(fieldKind)
	}
	var err error
	if a.kind, err = modrinth.ParseKind(loader, name); err != nil {
		http.NotFound(w, r)
		return a, false
	}
	return a, true
}

// firstKind is what a server on l is mostly extended with, "" if nothing is
// known of it.
func firstKind(l loaders.Loader) modrinth.Kind {
	for _, k := range modrinth.Kinds(l) {
		return k
	}
	return ""
}

// ids reads the project and the version a asks for; a page may leave the
// version out. It answers what is neither itself, with ok false.
func (a contentAsk) ids(w http.ResponseWriter, r *http.Request) (project, version modrinth.ID, ok bool) {
	project, err := modrinth.ParseID(a.form.Get(fieldProject))
	if v := a.form.Get(fieldVersion); err == nil && v != "" {
		version, err = modrinth.ParseID(v)
	}
	if err != nil {
		http.NotFound(w, r)
		return "", "", false
	}
	return project, version, true
}

// contentError is fileError for a request about content. Why Modrinth could
// not be read goes to the log.
func (p *pages) contentError(srv panel.Server, what string, err error) (int, string) {
	if errors.Is(err, panel.ErrModrinth) {
		p.log.Warn("server content", "action", what, "server_id", srv.ID, "err", err)
	}
	status, message := p.fileError(srv, what, err)
	if errors.Is(err, modrinth.ErrNotFound) {
		status = http.StatusNotFound
	}
	return status, message
}

func (p *pages) serverContent(w http.ResponseWriter, r *http.Request) {
	a, ok := p.askContent(w, r)
	if !ok {
		return
	}
	page := templates.ContentPage{}
	if a.form.Has(fieldQuery) {
		page.Query = a.form.Get(fieldQuery)
		found, err := p.panel.FindContent(r.Context(), actor(r), a.srv.ID, a.kind, page.Query, resultPage(a.form))
		if refused(w, r, err) {
			return
		}
		if err != nil {
			_, page.Error = p.contentError(a.srv, "search", err)
		} else {
			page.Results = resultsView(a, found)
		}
	}
	p.renderContent(w, r, http.StatusOK, a, page)
}

// resultPage is the page of results that form asks for, from 1.
func resultPage(form url.Values) int {
	n, err := strconv.Atoi(form.Get(fieldPage))
	if err != nil {
		return 1
	}
	return min(max(n, 1), maxResultPage)
}

func resultsView(a contentAsk, found modrinth.Found) *templates.ResultsView {
	v := &templates.ResultsView{}
	for _, project := range found.Projects {
		v.Rows = append(v.Rows, templates.ResultRow{
			Offer:       templates.Link{Label: project.Title, URL: contentURL(a.srv.ID, "/offer", a.kind, url.Values{fieldProject: {string(project.ID)}})},
			Description: project.Description, Side: sideLabels[project.Side], Downloads: count(project.Downloads) + " downloads",
		})
	}
	page := resultPage(a.form)
	last := min((found.Total+modrinth.PageSize-1)/modrinth.PageSize, maxResultPage)
	link := func(n int) string {
		return contentURL(a.srv.ID, "", a.kind, url.Values{fieldQuery: {a.form.Get(fieldQuery)}, fieldPage: {strconv.Itoa(n)}})
	}
	if last > 1 {
		v.Page = fmt.Sprintf("Page %d of %d", page, last)
	}
	if page > 1 {
		v.Older = link(page - 1)
	}
	if page < last {
		v.Newer = link(page + 1)
	}
	return v
}

// count is n, rounded so that it is read at a glance.
func count(n int) string {
	switch {
	case n < 1e3:
		return strconv.Itoa(n)
	case n < 1e6:
		return fmt.Sprintf("%.1f k", float64(n)/1e3)
	}
	return fmt.Sprintf("%.1f M", float64(n)/1e6)
}

// renderContent writes the page of a's kind of content with status, and
// what page says already: of the last change, or of a search.
func (p *pages) renderContent(w http.ResponseWriter, r *http.Request, status int, a contentAsk, page templates.ContentPage) {
	page.Server = templates.Link{Label: a.srv.Name, URL: serverURL(a.srv.ID)}
	page.Title, page.Kind, page.URL = kindLabels[a.kind], string(a.kind), serverURL(a.srv.ID)+"/content"
	page.Running = a.srv.State.Active()
	for _, k := range modrinth.Kinds(a.srv.Software.Loader) {
		page.Kinds = append(page.Kinds, templates.Tab{Link: templates.Link{Label: kindLabels[k], URL: contentURL(a.srv.ID, "", k, nil)}, Current: k == a.kind})
	}
	page.Task = p.contentTask(r, a)
	list, err := p.contentList(r, a)
	if refused(w, r, err) {
		return
	}
	if page.Task.Task != "" && errors.Is(err, nodeapi.ErrBusy) {
		list.Later, err = true, nil // the end of the task brings the list
	}
	if err != nil {
		listStatus, message := p.contentError(a.srv, "list what is there", err)
		if status == http.StatusOK {
			status = listStatus
		}
		page.Error, list.Empty = strings.TrimSpace(page.Error+" "+message), ""
	}
	page.List = list
	render(w, r, p.log, status, templates.Content(page))
}

// contentList is what a's server has of a's kind.
func (p *pages) contentList(r *http.Request, a contentAsk) (templates.ContentListView, error) {
	base := serverURL(a.srv.ID) + "/content"
	v := templates.ContentListView{
		URL: contentURL(a.srv.ID, "", a.kind, nil), Kind: string(a.kind), Empty: noContent[a.kind],
		UpdateURL: base + "/update", RemoveURL: base + "/remove",
	}
	if a.kind == modrinth.ResourcePack {
		pack, err := p.panel.ResourcePack(r.Context(), actor(r), a.srv.ID)
		v.Pack = packView(pack)
		return v, err
	}
	l, err := p.panel.Content(r.Context(), actor(r), a.srv.ID, a.kind)
	v.Offline = l.Offline
	for _, item := range l.Items {
		v.Rows = append(v.Rows, contentRow(item, a.srv.Software.Game, l.Offline))
		if item.Update.ID != "" {
			v.Updates = append(v.Updates, item.File)
		}
	}
	if len(v.Updates) > 0 {
		v.UpdateAll = fmt.Sprintf("Update all (%d)", len(v.Updates))
	}
	return v, err
}

func packView(pack panel.ResourcePack) *templates.PackView {
	if pack.URL == "" {
		return nil
	}
	v := &templates.PackView{Link: templates.Link{Label: pack.URL, URL: pack.URL}, Require: "They may refuse it."}
	if pack.Project.ID != "" {
		v.Link = projectLink(pack.Project)
	}
	if pack.Require {
		v.Require = "Those who refuse it can't join."
	}
	return v
}

func projectLink(p modrinth.Project) templates.Link {
	return templates.Link{Label: p.Title, URL: p.URL()}
}

// contentRow is the line of item on a server with Minecraft version game.
func contentRow(item panel.Item, game string, offline bool) templates.ContentRow {
	row := templates.ContentRow{File: item.File, Size: fileSize(item.Size)}
	switch {
	case offline:
		return row
	case item.Version.ID == "":
		row.Unknown = true
		return row
	case item.Update.ID != "":
		row.Update = versionLabel(item.Update)
	case !item.Fits:
		row.Misfit = "nothing for " + game
	}
	row.Project, row.Side, row.Version = projectLink(item.Project), sideLabels[item.Project.Side], versionLabel(item.Version)
	return row
}

// versionLabel is v's number, and how finished it is unless it is.
func versionLabel(v modrinth.Version) string {
	if v.Channel == modrinth.Release {
		return v.Number
	}
	return fmt.Sprintf("%s (%s)", v.Number, v.Channel)
}

// contentTask reads what the node is doing with the files of a's server.
func (p *pages) contentTask(r *http.Request, a contentAsk) templates.ContentTaskView {
	b, err := p.panel.Backups(r.Context(), actor(r), a.srv.ID)
	if err != nil {
		p.log.Warn("content status", "server_id", a.srv.ID, "err", err)
	}
	v := templates.ContentTaskView{URL: contentURL(a.srv.ID, "/task", a.kind, nil), Task: taskLine(b.Task)}
	if b.Last.Task == nodeapi.TaskContent {
		v.Last, v.Failed = lastLine(b.Last), b.Last.Failed
	}
	return v
}

// contentStatus answers the poll of a content page while a task runs. Once
// it has ended, the answer fires contentEvent.
func (p *pages) contentStatus(w http.ResponseWriter, r *http.Request) {
	a, ok := p.askContent(w, r)
	if !ok {
		return
	}
	v := p.contentTask(r, a)
	if v.Task == "" {
		w.Header().Set("HX-Trigger", contentEvent)
	}
	p.render(w, r, templates.ContentTask(v))
}

func (p *pages) offerContent(w http.ResponseWriter, r *http.Request) {
	a, ok := p.askContent(w, r)
	if !ok {
		return
	}
	project, version, ok := a.ids(w, r)
	if !ok {
		return
	}
	o, err := p.panel.OfferContent(r.Context(), actor(r), a.srv.ID, a.kind, project, version)
	if refused(w, r, err) {
		return
	}
	if err != nil {
		status, message := p.contentError(a.srv, "look that up", err)
		p.renderContent(w, r, status, a, templates.ContentPage{Error: message})
		return
	}
	p.render(w, r, templates.Offer(offerPage(a, o)))
}

func offerPage(a contentAsk, o panel.Offer) templates.OfferPage {
	software := softwareLabel(a.srv.Software)
	page := templates.OfferPage{
		Server: templates.Link{Label: a.srv.Name, URL: serverURL(a.srv.ID)}, Back: templates.Link{Label: kindLabels[a.kind], URL: contentURL(a.srv.ID, "", a.kind, nil)},
		Project: projectLink(o.Project), Description: o.Project.Description, Side: sideLabels[o.Project.Side],
		Kind: string(a.kind), ID: string(o.Project.ID), URL: serverURL(a.srv.ID) + "/content/offer",
	}
	for _, v := range o.Versions {
		page.Versions = append(page.Versions, templates.Option{Value: string(v.ID), Label: versionLabel(v), Selected: v.ID == o.Version.ID})
	}
	switch {
	case len(o.Versions) == 0:
		page.ProblemID, page.Problem = "offer-nothing", "It has nothing for "+software+"."
	case o.Version.ID == "":
		page.ProblemID, page.Problem = "offer-no-release", "It has no finished release for "+software+". Choose a version above if you want one all the same."
	case o.Version.ID == o.Installed.ID:
		page.ProblemID, page.Problem = "offer-installed", "The server has this version."
	default:
		page.Install = installOffer(a, o)
	}
	return page
}

func installOffer(a contentAsk, o panel.Offer) *templates.InstallOffer {
	v := &templates.InstallOffer{
		URL: serverURL(a.srv.ID) + "/content/install", Version: string(o.Version.ID), Button: "Install " + versionLabel(o.Version),
		Replaces: o.Replaces, Missing: projectLinks(o.Missing), Conflicts: projectLinks(o.Conflicts), Pack: a.kind == modrinth.ResourcePack,
	}
	if v.Pack {
		v.Button = "Ask players for " + versionLabel(o.Version)
	}
	if o.Replaces != "" {
		v.Button = "Replace " + versionLabel(o.Installed) + " with " + versionLabel(o.Version)
	}
	for _, n := range o.Needs {
		v.Needs = append(v.Needs, templates.Need{Project: projectLink(n.Project), Version: versionLabel(n.Version)})
	}
	return v
}

func projectLinks(list []modrinth.Project) []templates.Link {
	links := make([]templates.Link, 0, len(list))
	for _, p := range list {
		links = append(links, projectLink(p))
	}
	return links
}

// packNotice says when a change of the resource pack counts.
const packNotice = "Saved. The server uses it from its next start."

func (p *pages) installContent(w http.ResponseWriter, r *http.Request) {
	a, ok := p.askContent(w, r)
	if !ok {
		return
	}
	project, version, ok := a.ids(w, r)
	if !ok {
		return
	}
	if a.kind == modrinth.ResourcePack {
		err := p.panel.SetResourcePack(r.Context(), actor(r), a.srv.ID, project, version, a.form.Get(fieldRequire) == "yes")
		p.finishContent(w, r, a, packNotice, "set the resource pack", err)
		return
	}
	err := p.panel.InstallContent(r.Context(), actor(r), a.srv.ID, a.kind, project, version)
	p.finishContent(w, r, a, "Installing. The server uses it from its next start.", "install it", err)
}

func (p *pages) updateContent(w http.ResponseWriter, r *http.Request) {
	if a, ok := p.askContent(w, r); ok {
		err := p.panel.UpdateContent(r.Context(), actor(r), a.srv.ID, a.kind, a.form[fieldFile])
		p.finishContent(w, r, a, "Updating.", "update", err)
	}
}

func (p *pages) removeContent(w http.ResponseWriter, r *http.Request) {
	a, ok := p.askContent(w, r)
	if !ok {
		return
	}
	if a.kind == modrinth.ResourcePack {
		err := p.panel.RemoveResourcePack(r.Context(), actor(r), a.srv.ID)
		p.finishContent(w, r, a, packNotice, "remove the resource pack", err)
		return
	}
	files := a.form[fieldFile]
	err := p.panel.RemoveContent(r.Context(), actor(r), a.srv.ID, a.kind, files)
	p.finishContent(w, r, a, "Removed "+strings.Join(files, ", ")+".", "remove", err)
}

// finishContent writes a's page after a change: done, or what could not be
// done because of err.
func (p *pages) finishContent(w http.ResponseWriter, r *http.Request, a contentAsk, done, what string, err error) {
	if refused(w, r, err) {
		return
	}
	status, page := http.StatusOK, templates.ContentPage{Notice: done}
	if err != nil {
		page.Notice = ""
		status, page.Error = p.contentError(a.srv, what, err)
	}
	p.renderContent(w, r, status, a, page)
}

// checkUpgrade writes what of the content of the server in the path has
// nothing for the Minecraft version in the query.
func (p *pages) checkUpgrade(w http.ResponseWriter, r *http.Request) {
	srv, ok := p.owned(w, r)
	if !ok {
		return
	}
	game := r.URL.Query().Get(fieldVersion)
	if game == "" || len(game) > maxGame {
		http.NotFound(w, r)
		return
	}
	c, err := p.panel.CheckUpgrade(r.Context(), actor(r), srv.ID, game)
	if !refused(w, r, err) {
		p.render(w, r, templates.UpgradeCheck(p.upgradeCheck(srv, game, c, err)))
	}
}

// upgradeCheck is what c, or err in its place, says of an upgrade of srv to
// game.
func (p *pages) upgradeCheck(srv panel.Server, game string, c panel.UpgradeCheck, err error) templates.UpgradeCheckView {
	v := templates.UpgradeCheckView{
		URL: upgradeCheckURL(srv.ID), Trigger: checkTrigger, Version: game, Misfits: c.Misfits, Unknown: c.Unknown,
	}
	if err != nil {
		_, v.Status = p.contentError(srv, "check the server's mods and packs", err)
		v.Failed = true
	} else if len(c.Misfits) == 0 {
		v.Fits = "All that is from Modrinth has a version for " + game + ". Update it after the upgrade."
	}
	return v
}

func upgradeCheckURL(id int64) string { return serverURL(id) + "/upgrades/check" }

// checkTrigger has the check made again when another version is chosen.
const checkTrigger = "change from:closest form"

// pendingCheck is the place of a check that the page asks for once it is
// shown: Modrinth can take a while.
func pendingCheck(id int64) templates.UpgradeCheckView {
	return templates.UpgradeCheckView{URL: upgradeCheckURL(id), Trigger: "load, " + checkTrigger, Status: "Looking up the server's mods and packs..."}
}
