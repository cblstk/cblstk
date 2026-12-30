package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

const (
	// propertyPrefix starts the form's field of each property.
	propertyPrefix = "set."
	// maxPropertiesForm caps the form: a few long texts, percent-encoded.
	maxPropertiesForm = 64 << 10
	propertiesFile    = "server.properties"
)

func propertiesURL(id int64) string { return serverURL(id) + "/properties" }

// serverProperties shows the settings in a server's server.properties.
func (p *pages) serverProperties(w http.ResponseWriter, r *http.Request) {
	if srv, ok := p.owned(w, r); ok {
		p.renderProperties(w, r, http.StatusOK, srv, templates.PropertiesPage{}, nil)
	}
}

// setProperties saves the form. What can't be saved comes back as typed.
func (p *pages) setProperties(w http.ResponseWriter, r *http.Request) {
	srv, ok := p.owned(w, r)
	if !ok || !readFormOf(w, r, maxPropertiesForm) {
		return
	}
	values := map[string]string{}
	for field := range r.PostForm {
		if key, ok := strings.CutPrefix(field, propertyPrefix); ok {
			values[key] = r.PostForm.Get(field)
		}
	}
	err := p.panel.SetProperties(r.Context(), actor(r), srv.ID, r.PostForm.Get(fieldSum), values)
	if refused(w, r, err) {
		return
	}
	if err == nil {
		p.renderProperties(w, r, http.StatusOK, srv, templates.PropertiesPage{Note: templates.Note{Notice: "Saved."}}, nil)
		return
	}
	var note templates.PropertiesPage
	status := http.StatusBadRequest
	if pe, ok := errors.AsType[*panel.ProblemsError](err); ok {
		note.Problems = pe.Problems
	} else {
		var message string
		status, message = p.fileError(srv, "save the settings", err)
		note.Problems = []string{message}
	}
	if errors.Is(err, nodeapi.ErrFileChanged) {
		note.AgainURL = propertiesURL(srv.ID)
	}
	p.renderProperties(w, r, status, srv, note, r.PostForm)
}

// renderProperties writes the form with status and what note says of the
// last change. typed is the form that was refused, if one was: its values
// are shown, on the file it was made for.
func (p *pages) renderProperties(w http.ResponseWriter, r *http.Request, status int, srv panel.Server, note templates.PropertiesPage, typed url.Values) {
	ps, err := p.panel.Properties(r.Context(), actor(r), srv.ID)
	if refused(w, r, err) {
		return
	}
	page := note
	page.Server, page.Parts = p.head(r, srv), settingsParts(actor(r), srv, "Game")
	page.URL, page.Running = propertiesURL(srv.ID), srv.State.Active()
	if err != nil {
		readStatus, message := p.fileError(srv, "read the settings", err)
		status = max(status, readStatus)
		page.Problems = append(page.Problems, message)
		p.frame.page(w, r, status, templates.Properties(page))
		return
	}
	page.Sum, page.New = ps.Sum, ps.New
	if typed != nil {
		page.Sum = typed.Get(fieldSum)
	}
	if !ps.New {
		page.TextURL = serverURL(srv.ID) + "/files/edit?" + url.Values{fieldPath: {propertiesFile}}.Encode()
	}
	for _, f := range ps.Fields {
		if name := propertyPrefix + f.Key; typed.Has(name) {
			f.Value = typed.Get(name)
		}
		page.Fields = append(page.Fields, propertyField(f))
	}
	p.frame.page(w, r, status, templates.Properties(page))
}

// propertyLabels names the choices that don't name themselves.
var propertyLabels = strings.NewReplacer("true", "on", "false", "off", "minecraft:", "", "_", " ")

func propertyField(p panel.Property) templates.PropertyField {
	f := templates.PropertyField{Name: propertyPrefix + p.Key, Label: p.Label, Key: p.Key, Value: p.Value}
	if p.Kind == panel.PropertyNumber {
		f.Min, f.Max = strconv.Itoa(p.Min), strconv.Itoa(p.Max)
	}
	for _, c := range p.Choices {
		f.Options = append(f.Options, templates.Option{Value: c, Label: propertyLabels.Replace(c), Selected: c == p.Value})
	}
	return f
}
