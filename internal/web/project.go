package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/markup"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// The tabs of a project's page, as its address names them.
const (
	fieldTab       = "tab"
	tabDescription = "" // the first
	tabGallery     = "gallery"
	tabVersions    = "versions"
)

const (
	// shownVersions is how many versions the page describes, and shownNotes
	// how many bytes of their changelogs it reads.
	shownVersions = 20
	shownNotes    = markup.MaxBytes
	shownAuthors  = 5
	// imageAge is how long a browser keeps an image, and imageTime how long
	// it may take to fetch one.
	imageAge  = 24 * time.Hour
	imageTime = 2 * time.Minute
	dayLabel  = "2006-01-02"
)

// tabs are the parts of a project's page.
var tabs = []struct{ name, label string }{{tabDescription, "Description"}, {tabGallery, "Gallery"}, {tabVersions, "Versions"}}

// offerContent is a project's page: what there is to read about it, and what
// installing it takes.
func (p *pages) offerContent(w http.ResponseWriter, r *http.Request) {
	a, ok := p.askContent(w, r)
	if !ok {
		return
	}
	project, version, ok := a.ids(w, r)
	if !ok {
		return
	}
	tab := a.form.Get(fieldTab)
	if !slices.ContainsFunc(tabs, func(t struct{ name, label string }) bool { return t.name == tab }) {
		http.NotFound(w, r)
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
	page := offerPage(a, o)
	if a.kind != modrinth.Modpack {
		page.Server = p.head(r, a.srv)
	}
	if r.Header.Get("HX-Target") != "offer" { // or else another version was chosen: the rest is there
		page.About = p.about(r, a, project, tab)
	}
	p.frame.page(w, r, http.StatusOK, templates.Offer(page))
}

// projectURL is the address of project's page on a's server. more can name a
// version and a tab.
func (a contentAsk) projectURL(project modrinth.ID, more url.Values) string {
	q := url.Values{fieldProject: {string(project)}}
	for name, v := range more {
		if v[0] != "" {
			q[name] = v
		}
	}
	return contentURL(a.srv.ID, "/offer", a.kind, q)
}

// projectLink leads to project's page on a's server.
func (a contentAsk) projectLink(project modrinth.Project) templates.Link {
	return templates.Link{Label: project.Title, URL: a.projectURL(project.ID, nil)}
}

// projectTabs are the tabs of the page a asks for. They keep the version
// that was picked.
func projectTabs(a contentAsk, project modrinth.ID) []templates.Tab {
	var list []templates.Tab
	for _, t := range tabs {
		list = append(list, templates.Tab{
			Link: templates.Link{Label: t.label, URL: a.projectURL(project, url.Values{fieldVersion: {a.form.Get(fieldVersion)}, fieldTab: {t.name}})}, Current: t.name == a.form.Get(fieldTab),
		})
	}
	return list
}

// about looks up what tab shows of project. When Modrinth can't be read, the
// view says so.
func (p *pages) about(r *http.Request, a contentAsk, project modrinth.ID, tab string) *templates.AboutView {
	about, err := p.panel.AboutContent(r.Context(), actor(r), a.srv.ID, a.kind, project)
	if err != nil {
		_, message := p.contentError(a.srv, "look up its page", err)
		return &templates.AboutView{Error: message}
	}
	v := aboutView(about)
	switch tab {
	case tabGallery:
		v.Gallery = a.gallery(about.Gallery)
		if len(v.Gallery) == 0 {
			v.Nothing = "It has no gallery."
		}
	case tabVersions:
		list, err := p.panel.ContentHistory(r.Context(), actor(r), a.srv.ID, a.kind, project)
		if err != nil {
			_, v.Error = p.contentError(a.srv, "look up its versions", err)
			return v
		}
		a.history(v, project, list)
	default:
		v.Body, v.Nothing = a.read(about.Body)
		if v.Nothing == "" && len(v.Body) == 0 {
			v.Nothing = "It has no description."
		}
	}
	return v
}

func aboutView(about panel.About) *templates.AboutView {
	v := &templates.AboutView{Facts: []templates.Fact{
		{Label: "By", Text: authors(about.Authors)},
		{Label: "Downloads", Text: count(about.Downloads)},
		{Label: "Followers", Text: count(about.Followers)},
		{Label: "Updated", Text: about.Updated.UTC().Format(dayLabel)},
		{Label: "Licence", Text: licence(about.License), URL: about.License.URL},
		{Label: "Categories", Text: categoryNames(about.Categories)},
	}}
	v.Facts = slices.DeleteFunc(v.Facts, func(f templates.Fact) bool { return f.Text == "" })
	for _, l := range []templates.Link{
		{Label: "Source code", URL: about.Source}, {Label: "Issues", URL: about.Issues}, {Label: "Wiki", URL: about.Wiki}, {Label: "Discord", URL: about.Discord},
	} {
		if l.URL != "" {
			v.Links = append(v.Links, l)
		}
	}
	return v
}

// authors names the first few of names.
func authors(names []string) string {
	if more := len(names) - shownAuthors; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:shownAuthors], ", "), more)
	}
	return strings.Join(names, ", ")
}

// licence is the name of l, or if Modrinth has none its author's own.
func licence(l modrinth.License) string {
	if l.Name != "" {
		return l.Name
	}
	return strings.ReplaceAll(strings.TrimPrefix(l.ID, "LicenseRef-"), "-", " ")
}

func categoryNames(list []modrinth.Category) string {
	var names []string
	for _, c := range list {
		names = append(names, categoryLabel(c))
	}
	return strings.Join(names, ", ")
}

// modrinthPages is what links in a project's texts are relative to.
var modrinthPages = &url.URL{Scheme: "https", Host: "modrinth.com", Path: "/"}

// read reads an author's text for a page about a's server. problem says why
// there is nothing to show, if so.
func (a contentAsk) read(text string) (nodes []markup.Node, problem string) {
	site := markup.Site{Base: modrinthPages, Image: func(u *url.URL) (string, bool) {
		i, ok := modrinth.ImageAt(u)
		return a.imageURL(i), ok
	}}
	nodes, err := site.Parse(text)
	if err != nil {
		return nil, "It is too long to show here. Read it on Modrinth."
	}
	return nodes, ""
}

func (a contentAsk) gallery(shots []modrinth.Shot) []templates.ShotView {
	var list []templates.ShotView
	for _, s := range shots {
		list = append(list, templates.ShotView{Preview: a.imageURL(s.Preview), Full: a.imageURL(s.Full), Title: s.Title, Description: s.Description})
	}
	return list
}

// history puts the newest of versions in v.
func (a contentAsk) history(v *templates.AboutView, project modrinth.ID, versions []modrinth.Version) {
	switch {
	case len(versions) == 0:
		v.Nothing = "It has no version " + a.fitting() + "."
	case len(versions) > shownVersions:
		v.More = fmt.Sprintf("These are the newest %d of %d %s. The others are in the list above.", shownVersions, len(versions), a.fitting())
		versions = versions[:shownVersions]
	}
	left := shownNotes
	for _, version := range versions {
		view := templates.VersionView{
			Pick:      templates.Link{Label: a.versionLabel(version), URL: a.projectURL(project, url.Values{fieldVersion: {string(version.ID)}, fieldTab: {tabVersions}})},
			Published: version.Published.UTC().Format(dayLabel),
		}
		if left -= len(version.Changelog); left < 0 {
			view.Problem = "It is too long to show here. Read it on Modrinth."
		} else if view.Notes, view.Problem = a.read(version.Changelog); view.Problem == "" && len(view.Notes) == 0 {
			view.Problem = "Its author says nothing about it."
		}
		v.Versions = append(v.Versions, view)
	}
}

// imageURL is where the panel shows i, "" for none.
func (a contentAsk) imageURL(i modrinth.Image) string {
	if i.Path() == "" {
		return ""
	}
	return contentBase(a.srv.ID) + "/image?" + url.Values{fieldPath: {i.Path()}}.Encode()
}

// contentImage passes on an image of Modrinth's, so that a browser asks
// nobody but the panel for anything.
func (p *pages) contentImage(w http.ResponseWriter, r *http.Request) {
	a, ok := p.askContent(w, r)
	if !ok {
		return
	}
	i, err := modrinth.ParseImage(a.form.Get(fieldPath))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	image, err := p.panel.ContentImage(r.Context(), actor(r), a.srv.ID, i)
	switch {
	case refused(w, r, err):
		return
	case errors.Is(err, modrinth.ErrNotFound), errors.Is(err, modrinth.ErrNoImage):
		http.NotFound(w, r)
		return
	case err != nil && r.Context().Err() != nil: // whoever asked has left the page
		return
	case err != nil:
		status, message := p.contentError(a.srv, "fetch an image", err)
		http.Error(w, message, status)
		return
	}
	p.passOn(w, r, a.srv, i, image)
}

// passOn answers with image, which is i, and closes it.
func (p *pages) passOn(w http.ResponseWriter, r *http.Request, srv panel.Server, i modrinth.Image, image modrinth.Picture) {
	defer func() { _ = image.Close() }()
	h := w.Header()
	h.Set("Content-Type", image.Type)
	h.Set("Content-Length", strconv.FormatInt(image.Size, 10))
	h.Set("Cache-Control", fmt.Sprintf("private, max-age=%d", int(imageAge.Seconds())))
	// Only so many images are read at a time, so none waits for a browser
	// that has stopped reading.
	slow := http.NewResponseController(w)
	_ = slow.SetWriteDeadline(time.Now().Add(imageTime)) // the tests' writer has none
	defer func() { _ = slow.SetWriteDeadline(time.Time{}) }()
	if _, err := io.Copy(w, image); err != nil && r.Context().Err() == nil {
		p.log.Warn("pass on an image", "server_id", srv.ID, "image", i.Path(), "err", err)
	}
}
