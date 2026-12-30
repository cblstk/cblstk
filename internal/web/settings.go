package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// The settings' fields. The form of when a server sleeps has the first, that of when
// it is backed up the others.
const (
	fieldSleepAfter  = "sleep_after_min"
	fieldBackupEvery = "backup_every_h"
	fieldBackupKeep  = "backup_keep"
)

// settingsNote is what the last change of the settings did, or why it was refused
// and what was typed.
type settingsNote struct {
	notice   string
	problems []string
	typed    url.Values
}

// serverSettings is the page of a server's own settings.
func (p *pages) serverSettings(w http.ResponseWriter, r *http.Request) {
	if srv, ok := p.owned(w, r); ok {
		p.renderSettings(w, r, http.StatusOK, srv, editNote{}, settingsNote{})
	}
}

// renderSettings writes that page with status and what the notes say.
func (p *pages) renderSettings(w http.ResponseWriter, r *http.Request, status int, srv panel.Server, edit editNote, sleep settingsNote) {
	page := templates.ServerSettingsPage{
		Server: p.head(r, srv), Parts: settingsParts(actor(r), srv, "Server"), Edit: p.editView(r, srv, edit), Sleep: settingsView(srv, sleep),
	}
	if r.URL.Query().Get("upgrade") == "show" && page.Edit.UpgradeURL != "" {
		upgrade, ok := p.openUpgrade(w, r, srv)
		if !ok {
			return
		}
		page.Edit.Upgrade = &upgrade
	}
	p.frame.page(w, r, status, templates.ServerSettings(page))
}

// changeSettings stores the settings that the form has for the server in the path;
// one that it hasn't stays as it is. It writes the page the form is on with what it
// did. Values the panel refuses come back as typed, with every problem, as a 400.
// Anyone who may not change the settings gets a bare 403 or 404.
func (p *pages) changeSettings(w http.ResponseWriter, r *http.Request) {
	srv, ok := p.owned(w, r)
	if !ok || !readForm(w, r) {
		return
	}
	value := settingValue(srv, r.PostForm)
	st, err := panel.ParseSettings(value(fieldSleepAfter), value(fieldBackupEvery), value(fieldBackupKeep))
	if err == nil {
		err = p.panel.SetSettings(r.Context(), actor(r), srv.ID, st)
	}
	status, note := http.StatusOK, settingsNote{notice: "Saved."}
	if err != nil {
		refusal, ok := errors.AsType[*panel.ProblemsError](err)
		if !ok {
			fail(w, r, p.log, err)
			return
		}
		status, note = http.StatusBadRequest, settingsNote{problems: refusal.Problems, typed: r.PostForm}
	} else {
		srv.Settings = st
	}
	if r.PostForm.Has(fieldSleepAfter) {
		p.renderSettings(w, r, status, srv, editNote{}, note)
		return
	}
	p.renderBackups(w, r, status, srv, backupsNotes{schedule: note})
}

// settingValue gives each of srv's settings: as typed, or as it is stored.
func settingValue(srv panel.Server, typed url.Values) func(field string) string {
	stored := map[string]int{
		fieldSleepAfter: srv.Settings.SleepAfterMin, fieldBackupEvery: srv.Settings.BackupEveryH, fieldBackupKeep: srv.Settings.BackupKeep,
	}
	return func(field string) string {
		if typed.Has(field) {
			return typed.Get(field)
		}
		return strconv.Itoa(stored[field])
	}
}

// settingsView is srv's settings, with what note says.
func settingsView(srv panel.Server, note settingsNote) templates.SettingsView {
	value := settingValue(srv, note.typed)
	return templates.SettingsView{
		URL:   serverURL(srv.ID) + "/settings",
		Sleep: templates.SettingField{Value: value(fieldSleepAfter), Min: "0", Max: strconv.Itoa(panel.MaxSleepAfterMin)},
		Every: templates.SettingField{Value: value(fieldBackupEvery), Min: "0", Max: strconv.Itoa(panel.MaxBackupEveryH)},
		Keep:  templates.SettingField{Value: value(fieldBackupKeep), Min: strconv.Itoa(panel.MinBackupKeep), Max: strconv.Itoa(panel.MaxBackupKeep)},
		Note:  templates.Note{Notice: note.notice, Problems: note.problems},
	}
}
