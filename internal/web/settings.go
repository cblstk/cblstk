package web

import (
	"errors"
	"net/http"
	"strconv"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// The settings form's fields.
const (
	fieldSleepAfter  = "sleep_after_min"
	fieldBackupEvery = "backup_every_h"
	fieldBackupKeep  = "backup_keep"
)

// changeSettings stores the settings the form holds for the server in the
// path, and writes the server page with what it did. Values the panel
// refuses come back as typed, with every problem, as a 400. Anyone who
// may not change the settings gets a bare 403 or 404.
func (p *pages) changeSettings(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	by, form := actor(r), r.PostForm
	st, err := panel.ParseSettings(form.Get(fieldSleepAfter), form.Get(fieldBackupEvery), form.Get(fieldBackupKeep))
	if err == nil {
		err = p.panel.SetSettings(r.Context(), by, id, st)
	}
	if refused(w, r, err) {
		return
	}
	note := templates.SettingsView{Notice: "Saved."}
	status := http.StatusOK
	if err != nil {
		se, ok := errors.AsType[*panel.ProblemsError](err)
		if !ok {
			fail(w, r, p.log, err)
			return
		}
		status, note = http.StatusBadRequest, templates.SettingsView{Problems: se.Problems}
		note.Sleep.Value, note.Every.Value, note.Keep.Value = form.Get(fieldSleepAfter), form.Get(fieldBackupEvery), form.Get(fieldBackupKeep)
	}
	srv, ok := p.server(w, r)
	if !ok {
		return
	}
	// Nothing was stored, so this picks the answer only: the panel decides
	// who may change the settings.
	if !panel.Can(by, srv.Role, panel.RoleOwner) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	p.renderServer(w, r, status, srv, pageNotes{settings: note})
}

// settingsView is srv's settings section, with note's notice, or its
// problems and the values as typed.
func settingsView(srv panel.Server, note templates.SettingsView) templates.SettingsView {
	v := note
	v.URL = serverURL(srv.ID) + "/settings"
	v.Sleep.Min, v.Sleep.Max = "0", strconv.Itoa(panel.MaxSleepAfterMin)
	v.Every.Min, v.Every.Max = "0", strconv.Itoa(panel.MaxBackupEveryH)
	v.Keep.Min, v.Keep.Max = strconv.Itoa(panel.MinBackupKeep), strconv.Itoa(panel.MaxBackupKeep)
	if len(v.Problems) == 0 {
		v.Sleep.Value = strconv.Itoa(srv.Settings.SleepAfterMin)
		v.Every.Value = strconv.Itoa(srv.Settings.BackupEveryH)
		v.Keep.Value = strconv.Itoa(srv.Settings.BackupKeep)
	}
	return v
}
