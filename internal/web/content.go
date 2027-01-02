package web

import (
	"errors"
	"fmt"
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

// The content forms' fields, and the query's.
const (
	fieldKind    = "kind"
	fieldQuery   = "q"
	fieldPage    = "page"
	fieldProject = "project"
	fieldRequire = "require"
	// fieldCategory is a category to search in; each kind of them has one.
	fieldCategory = "category"
	fieldSort     = "sort"
	fieldSwitch   = "to" // on or off
)

const (
	// maxContentForm caps the form that names files: a server's folder of
	// them, percent-encoded.
	maxContentForm = 256 << 10
	// maxResultPage is the last page of a search: nobody reads that far.
	maxResultPage = 500
	// maxCategories is more than there are kinds of categories.
	maxCategories = 8
	// maxGame is longer than any Minecraft version.
	maxGame = 64
	// contentEvent is the htmx event that tells a content page that a task
	// has ended, so that it lists the files again.
	contentEvent = "content-changed"
)

// kindLabels name the kinds of content, as a server's page of it does.
var kindLabels = map[modrinth.Kind]string{
	modrinth.Mod: "Mods", modrinth.Plugin: "Plugins", modrinth.DataPack: "Data packs", modrinth.ResourcePack: "Resource pack",
	modrinth.Modpack: "Modpacks",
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

// sortLabels name the orders of a search.
var sortLabels = map[modrinth.Sort]string{
	modrinth.SortRelevance: "Relevance", modrinth.SortDownloads: "Downloads", modrinth.SortFollowers: "Followers",
	modrinth.SortNewest: "Newest", modrinth.SortUpdated: "Recently updated",
}

// everythingBy is the title of all there is, in each order.
var everythingBy = map[modrinth.Sort]string{
	modrinth.SortRelevance: "Most popular", modrinth.SortDownloads: "Most downloaded", modrinth.SortFollowers: "Most followed",
	modrinth.SortNewest: "Newest", modrinth.SortUpdated: "Recently updated",
}

// packsURL is where a modpack is found for a new server. Its pages are those
// of a server's content, without a server.
const packsURL = "/servers/new/modpacks"

// contentBase is where the pages about server id's content are, or about
// modpacks for panel.NoServer.
func contentBase(id int64) string {
	if id == panel.NoServer {
		return packsURL
	}
	return serverURL(id) + "/content"
}

// contentURL is the address of a page about server id's content of kind k.
func contentURL(id int64, page string, k modrinth.Kind, more url.Values) string {
	q := url.Values{fieldKind: {string(k)}}
	for name, v := range more {
		q[name] = v
	}
	return contentBase(id) + page + "?" + q.Encode()
}

// contentAsk is a request about a server's content, from its owner, or about
// modpacks, from an admin.
type contentAsk struct {
	srv  panel.Server // zero for modpacks, as panel.NoServer is
	kind modrinth.Kind
	form url.Values // the form, or the query of a page
	// chosen are the files that a refused change was about: they stay ticked.
	chosen []string
}

// askContent reads a request about the content of the server in the path. A
// page that names no kind is about the first. It answers itself, with ok
// false, whoever may not ask, and a kind the server does not take. A path
// without a server is about modpacks.
func (p *pages) askContent(w http.ResponseWriter, r *http.Request) (a contentAsk, ok bool) {
	if r.PathValue("id") == "" {
		if !actor(r).Admin { // the page alone asks the panel nothing
			http.Error(w, "forbidden", http.StatusForbidden)
			return a, false
		}
		return contentAsk{kind: modrinth.Modpack, form: r.URL.Query()}, true
	}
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
		if page.Results, ok = p.search(w, r, a); !ok {
			return
		}
	}
	p.renderContent(w, r, http.StatusOK, a, page)
}

// contentResults writes what a search found: the most popular if there are
// no words in it. The page asks for that once it is shown, and again for
// every search made in it, whose address it then gets.
func (p *pages) contentResults(w http.ResponseWriter, r *http.Request) {
	a, ok := p.askContent(w, r)
	if !ok {
		return
	}
	v, ok := p.search(w, r, a)
	if !ok {
		return
	}
	if a.form.Has(fieldQuery) {
		w.Header().Set("HX-Replace-Url", searchURL(a, "", resultPage(a.form)))
	}
	p.render(w, r, templates.Results(*v))
}

// search looks for what a's form asks for. It answers itself, with ok false,
// whoever may not ask, and a category or an order that can't be one. When
// Modrinth can't be read, the view says so.
func (p *pages) search(w http.ResponseWriter, r *http.Request, a contentAsk) (v *templates.ResultsView, ok bool) {
	categories, err := parseCategories(a.form[fieldCategory])
	if err != nil {
		http.NotFound(w, r)
		return nil, false
	}
	sort, err := modrinth.ParseSort(a.form.Get(fieldSort))
	if err != nil {
		http.NotFound(w, r)
		return nil, false
	}
	found, err := p.panel.FindContent(r.Context(), actor(r), a.srv.ID, a.kind, panel.ContentSearch{
		Words: a.form.Get(fieldQuery), Categories: categories, Sort: sort, Page: resultPage(a.form),
	})
	if refused(w, r, err) {
		return nil, false
	}
	if err != nil {
		v = &templates.ResultsView{}
		_, v.Error = p.contentError(a.srv, "search", err)
		return v, true
	}
	return resultsView(a, sort, found), true
}

// parseCategories reads the categories chosen in a form; "" is no choice.
func parseCategories(names []string) ([]modrinth.Category, error) {
	var list []modrinth.Category
	for _, name := range names {
		if name == "" {
			continue
		}
		c, err := modrinth.ParseCategory(name)
		if err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	if len(list) > maxCategories {
		return nil, fmt.Errorf("%w: %d at once", modrinth.ErrInvalidCategory, len(list))
	}
	return list, nil
}

// searchURL is the address of page n of a's search: of the whole page, or
// with "/results" for sub of what it found alone.
func searchURL(a contentAsk, sub string, n int) string {
	q := url.Values{
		fieldQuery: {a.form.Get(fieldQuery)}, fieldPage: {strconv.Itoa(n)},
		fieldCategory: slices.DeleteFunc(slices.Clone(a.form[fieldCategory]), func(s string) bool { return s == "" }),
	}
	if sort := a.form.Get(fieldSort); sort != "" && sort != string(modrinth.SortRelevance) { // that is what it is without
		q.Set(fieldSort, sort)
	}
	return contentURL(a.srv.ID, sub, a.kind, q)
}

// resultsURL is where a page about server id's content gets results from.
func resultsURL(id int64) string { return contentBase(id) + "/results" }

// resultPage is the page of results that form asks for, from 1.
func resultPage(form url.Values) int {
	n, err := strconv.Atoi(form.Get(fieldPage))
	if err != nil {
		return 1
	}
	return min(max(n, 1), maxResultPage)
}

func resultsView(a contentAsk, sort modrinth.Sort, found panel.ContentFound) *templates.ResultsView {
	v := &templates.ResultsView{
		Title: everythingBy[sort], Nothing: "Nothing here " + a.fitting() + ".", URL: resultsURL(a.srv.ID),
		Filters: append(filters(found.Groups, a.form[fieldCategory]), sortFilter(sort)),
	}
	if a.form.Get(fieldQuery) != "" {
		v.Title = "Results"
	}
	for _, project := range found.Projects {
		v.Rows = append(v.Rows, templates.ResultRow{
			Offer: a.projectLink(project), Icon: a.imageURL(project.Icon), Author: project.Author,
			Description: project.Description, Side: sideLabels[project.Side], Downloads: count(project.Downloads) + " downloads",
			Sorted: sortedBy(project, sort),
		})
	}
	page := resultPage(a.form)
	last := min((found.Total+modrinth.PageSize-1)/modrinth.PageSize, maxResultPage)
	link := func(n int) templates.PageLink {
		return templates.PageLink{URL: searchURL(a, "", n), Part: searchURL(a, "/results", n)}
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

// sortedBy is what puts p where it is in order sort, unless that is its
// downloads, which every result shows, or its relevance, which nobody knows.
func sortedBy(p modrinth.Project, sort modrinth.Sort) string {
	switch {
	case sort == modrinth.SortFollowers:
		return count(p.Followers) + " followers"
	case sort == modrinth.SortNewest && !p.Created.IsZero():
		return "created " + p.Created.UTC().Format(dayLabel)
	case sort == modrinth.SortUpdated && !p.Updated.IsZero():
		return "updated " + p.Updated.UTC().Format(dayLabel)
	}
	return ""
}

// sortFilter is the choice of an order, with chosen chosen.
func sortFilter(chosen modrinth.Sort) templates.Filter {
	f := templates.Filter{ID: "search-sort", Name: fieldSort, Label: "Sort by"}
	for _, s := range modrinth.Sorts() {
		f.Options = append(f.Options, templates.Option{Value: string(s), Label: sortLabels[s], Selected: s == chosen})
	}
	return f
}

// filters are the choices of a category in each of groups, those in chosen
// chosen.
func filters(groups []modrinth.CategoryGroup, chosen []string) []templates.Filter {
	var list []templates.Filter
	for _, g := range groups {
		f := templates.Filter{ID: "filter-" + g.Name, Name: fieldCategory, Label: groupLabel(g.Name), Options: []templates.Option{{Label: "Any"}}}
		for _, c := range g.Categories {
			f.Options = append(f.Options, templates.Option{
				Value: string(c), Label: categoryLabel(c), Selected: slices.Contains(chosen, string(c)),
			})
		}
		list = append(list, f)
	}
	return list
}

// groupLabel is Modrinth's name for a kind of categories, for one of them.
func groupLabel(name string) string {
	if name == "categories" {
		return "Category"
	}
	return capitalized(strings.TrimSuffix(name, "s"))
}

// categoryLabels are the categories whose names don't say it as Modrinth's
// own pages do.
var categoryLabels = map[modrinth.Category]string{
	"worldgen": "World generation", "gui": "GUI", "8x-": "8x or lower", "512x+": "512x or higher",
}

func categoryLabel(c modrinth.Category) string {
	if label, ok := categoryLabels[c]; ok {
		return label
	}
	return capitalized(strings.ReplaceAll(string(c), "-", " "))
}

func capitalized(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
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
	page.Title, page.Kind, page.URL, page.ResultsURL = kindLabels[a.kind], string(a.kind), contentBase(a.srv.ID), resultsURL(a.srv.ID)
	if page.Results == nil { // Modrinth can take a while: the page asks for them
		page.Results = &templates.ResultsView{Pending: contentURL(a.srv.ID, "/results", a.kind, nil)}
	}
	if a.kind == modrinth.Modpack {
		p.frame.page(w, r, status, templates.Modpacks(page))
		return
	}
	page.Server, page.Running = p.head(r, a.srv), a.srv.State.Active()
	page.Kinds = contentTabs(a.srv, a.kind)
	page.UpdatesURL = contentURL(a.srv.ID, "/updates", a.kind, nil)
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
	p.frame.page(w, r, status, templates.Content(page))
}

// contentTabs lead to srv's content of each kind, and to its modpack if it is
// made of one. The page is about current.
func contentTabs(srv panel.Server, current modrinth.Kind) []templates.Tab {
	var list []templates.Tab
	for _, k := range modrinth.Kinds(srv.Software.Loader) {
		list = append(list, templates.Tab{Link: templates.Link{Label: kindLabels[k], URL: contentURL(srv.ID, "", k, nil)}, Current: k == current})
	}
	if srv.Pack != "" {
		list = append(list, templates.Tab{Link: templates.Link{Label: "Modpack", URL: modpackURL(srv.ID)}, Current: current == modrinth.Modpack})
	}
	return list
}

// contentList is what a's server has of a's kind.
func (p *pages) contentList(r *http.Request, a contentAsk) (templates.ContentListView, error) {
	base := serverURL(a.srv.ID) + "/content"
	v := templates.ContentListView{
		URL: contentURL(a.srv.ID, "", a.kind, nil), Kind: string(a.kind), Empty: noContent[a.kind],
		UpdateURL: base + "/update", SwitchURL: base + "/switch", RemoveURL: base + "/remove",
	}
	if a.kind == modrinth.ResourcePack {
		pack, err := p.panel.ResourcePack(r.Context(), actor(r), a.srv.ID)
		v.Pack = a.packView(pack)
		return v, err
	}
	l, err := p.panel.Content(r.Context(), actor(r), a.srv.ID, a.kind)
	v.Offline = l.Offline
	for _, item := range l.Items {
		group := &v.On
		if item.Off {
			group = &v.Off
		}
		*group = append(*group, a.contentRow(item, l.Offline))
		if item.Update.ID != "" {
			v.Updates = append(v.Updates, item.File)
		}
	}
	v.OffLabel = fmt.Sprintf("Switched off (%d)", len(v.Off))
	if len(v.Updates) > 0 {
		v.UpdateAll = fmt.Sprintf("Update all %s (%d)", strings.ToLower(kindLabels[a.kind]), len(v.Updates))
	}
	return v, err
}

func (a contentAsk) packView(pack panel.ResourcePack) *templates.PackView {
	if pack.URL == "" {
		return nil
	}
	v := &templates.PackView{Link: templates.Link{Label: pack.URL, URL: pack.URL}, Require: "They may refuse it."}
	if pack.Project.ID != "" {
		v.Link, v.Icon = a.projectLink(pack.Project), a.imageURL(pack.Project.Icon)
	}
	if pack.Require {
		v.Require = "Those who refuse it can't join."
	}
	return v
}

// projectLink leads to p's page on Modrinth.
func projectLink(p modrinth.Project) templates.Link {
	return templates.Link{Label: p.Title, URL: p.URL()}
}

// contentRow is the line of item in the list of a's server.
func (a contentAsk) contentRow(item panel.Item, offline bool) templates.ContentRow {
	row := templates.ContentRow{ID: "content-" + url.PathEscape(item.File), File: item.File, Size: fileSize(item.Size), Chosen: slices.Contains(a.chosen, item.File)}
	switch {
	case offline:
		return row
	case item.Version.ID == "":
		row.Unknown = true
		return row
	case item.Update.ID != "":
		row.Update = versionLabel(item.Update)
	case !item.Fits:
		row.Misfit = "nothing for " + a.srv.Software.Game
	}
	row.Project, row.Icon = a.projectLink(item.Project), a.imageURL(item.Project.Icon)
	row.Side, row.Version = sideLabels[item.Project.Side], versionLabel(item.Version)
	if len(item.NeedsOff) > 0 {
		row.NeedsOff = "needs " + projectNames(item.NeedsOff) + ": switched off"
	}
	return row
}

func projectNames(list []modrinth.Project) string {
	var names []string
	for _, p := range list {
		names = append(names, p.Title)
	}
	return strings.Join(names, ", ")
}

// versionLabel is v's number, and how finished it is unless it is.
func versionLabel(v modrinth.Version) string {
	if v.Channel == modrinth.Release {
		return v.Number
	}
	return fmt.Sprintf("%s (%s)", v.Number, v.Channel)
}

// versionLabel is versionLabel, for a modpack with what it runs on: a server
// has that already.
func (a contentAsk) versionLabel(v modrinth.Version) string {
	if a.kind != modrinth.Modpack || len(v.Games) == 0 {
		return versionLabel(v)
	}
	var names []string
	for _, l := range loaders.All() {
		if slices.Contains(v.Loaders, string(l)) {
			names = append(names, loaderLabels[l])
		}
	}
	games := v.Games[0]
	if last := v.Games[len(v.Games)-1]; last != games {
		games += " to " + last
	}
	return versionLabel(v) + " - " + strings.Join(append(names, games), " ")
}

// fitting says what content a looks for, after "nothing" or the like.
func (a contentAsk) fitting() string {
	if a.kind == modrinth.Modpack {
		return "that cblstk can install"
	}
	return "for this server"
}

// contentTask reads what the node is doing with the files of a's server.
func (p *pages) contentTask(r *http.Request, a contentAsk) templates.ContentTaskView {
	return p.taskOf(r, a.srv, nodeapi.TaskContent, contentURL(a.srv.ID, "/task", a.kind, nil))
}

// taskOf reads what the node is doing with srv's files, and how its last task
// ended if that was a kind. The view is polled at url.
func (p *pages) taskOf(r *http.Request, srv panel.Server, kind nodeapi.Task, url string) templates.ContentTaskView {
	b, err := p.panel.Backups(r.Context(), actor(r), srv.ID)
	if err != nil {
		p.log.Warn("content status", "server_id", srv.ID, "err", err)
	}
	v := templates.ContentTaskView{URL: url, Task: taskLine(b.Task)}
	if b.Last.Task == kind {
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

func offerPage(a contentAsk, o panel.Offer) templates.OfferPage {
	page := templates.OfferPage{
		Back:    templates.Link{Label: kindLabels[a.kind], URL: contentURL(a.srv.ID, "", a.kind, nil)},
		Project: projectLink(o.Project), Icon: a.imageURL(o.Project.Icon), Description: o.Project.Description, Side: sideLabels[o.Project.Side],
		Tabs: projectTabs(a, o.Project.ID), Tab: a.form.Get(fieldTab),
		Kind: string(a.kind), ID: string(o.Project.ID), URL: contentBase(a.srv.ID) + "/offer",
	}
	if a.kind == modrinth.Modpack {
		page.Server.Link = templates.Link{Label: "New server", URL: newServerURL} // there is none yet
	}
	for _, v := range o.Versions {
		page.Versions = append(page.Versions, templates.Option{Value: string(v.ID), Label: a.versionLabel(v), Selected: v.ID == o.Version.ID})
	}
	software := loaderLabels[a.srv.Software.Loader] + " " + a.srv.Software.Game
	switch {
	case len(o.Versions) == 0 && a.kind == modrinth.Modpack:
		page.ProblemID, page.Problem = "offer-nothing", "It has nothing "+a.fitting()+"."
	case len(o.Versions) == 0:
		page.ProblemID, page.Problem = "offer-nothing", "It has nothing for "+software+"."
	case a.kind == modrinth.Modpack:
		page.Pack = packOffer(o.Version)
	case o.Version.ID == o.Installed.ID:
		page.ProblemID, page.Problem = "offer-installed", "The server has this version."
	default:
		page.Install = installOffer(a, o)
		page.Install.Unfinished = unfinished(o, software)
	}
	return page
}

// packOffer leads to the form for a new server made of v.
func packOffer(v modrinth.Version) *templates.PackOffer {
	offer := &templates.PackOffer{URL: newServerURL, Version: string(v.ID), Button: "Make a server of " + versionLabel(v)}
	if v.Channel != modrinth.Release {
		offer.Unfinished = "Its author calls this version " + aChannel(v.Channel) + ". It may have serious bugs."
	}
	return offer
}

// unfinished says what of o its authors do not call finished, "" if they do.
func unfinished(o panel.Offer, software string) string {
	var said []string
	if o.Version.Channel != modrinth.Release {
		said = append(said, "Its author calls this version "+aChannel(o.Version.Channel)+".")
		if !slices.ContainsFunc(o.Versions, func(v modrinth.Version) bool { return v.Channel == modrinth.Release }) {
			said[0] = "It has no finished release for " + software + " yet: its author calls this version " + aChannel(o.Version.Channel) + "."
		}
	}
	var along []string
	for _, n := range o.Needs {
		if n.Version.Channel != modrinth.Release {
			along = append(along, n.Project.Title+" "+versionLabel(n.Version))
		}
	}
	if len(along) > 0 {
		said = append(said, "It brings along what is not finished: "+strings.Join(along, ", ")+".")
	}
	if len(said) > 0 {
		said = append(said, "It may have serious bugs: back the server up first.")
	}
	return strings.Join(said, " ")
}

// aChannel is c with its article.
func aChannel(c modrinth.Channel) string {
	if c == modrinth.Alpha {
		return "an alpha"
	}
	return "a " + string(c)
}

func installOffer(a contentAsk, o panel.Offer) *templates.InstallOffer {
	v := &templates.InstallOffer{
		URL: serverURL(a.srv.ID) + "/content/install", Version: string(o.Version.ID), Button: "Install " + versionLabel(o.Version),
		Missing: projectLinks(o.Missing), Conflicts: projectLinks(o.Conflicts), Off: projectLinks(o.Off), Pack: a.kind == modrinth.ResourcePack,
	}
	if v.Pack {
		v.Button = "Ask players for " + versionLabel(o.Version)
	}
	if o.Replaces != "" {
		v.Replaces = "This replaces " + o.Replaces + ". The server must be stopped."
		if nodeapi.SwitchedOff(o.Replaces) {
			v.Replaces += " It stays switched off."
		}
		v.Button = "Replace " + versionLabel(o.Installed) + " with " + versionLabel(o.Version)
	}
	for _, n := range o.Needs {
		v.Needs = append(v.Needs, templates.Need{Project: projectLink(n.Project), Version: versionLabel(n.Version)})
	}
	return v
}

func projectLinks(list []modrinth.Project) []templates.Link {
	var links []templates.Link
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

func (p *pages) switchContent(w http.ResponseWriter, r *http.Request) {
	a, ok := p.askContent(w, r)
	if !ok {
		return
	}
	to := a.form.Get(fieldSwitch)
	if to != "on" && to != "off" {
		http.NotFound(w, r)
		return
	}
	files := a.form[fieldFile]
	err := p.panel.SwitchContent(r.Context(), actor(r), a.srv.ID, a.kind, files, to == "on")
	var names []string
	for _, file := range files {
		names = append(names, nodeapi.SwitchName(file, false))
	}
	p.finishContent(w, r, a, "Switched "+to+" "+strings.Join(names, ", ")+".", "switch "+to, err)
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
		page.Notice, a.chosen = "", a.form[fieldFile]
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
