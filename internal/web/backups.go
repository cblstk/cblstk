package web

import (
	"cmp"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// backupLabel is how a backup is named on the page: when it was made.
const backupLabel = "2006-01-02 15:04:05 UTC"

// backupsNotes is what the page of the backups says of the last change, in the box that
// it was made in.
type backupsNotes struct {
	list     backupNote
	schedule settingsNote
	copying  string
}

// backupNote is what the last backup action did, or why it failed, and the
// restore it asks the user to confirm, if any.
type backupNote struct {
	notice  string
	err     string
	confirm *restoreAsk
}

// restoreAsk is a restore to confirm.
type restoreAsk struct {
	name       nodeapi.BackupName
	copy       bool // of the off-site copy
	passphrase bool // which was made with another passphrase than the stored one
}

// view is a as the page asks it of server id's user.
func (a restoreAsk) view(id int64) *templates.RestoreConfirm {
	at := a.name.At().Format(backupLabel)
	if a.copy {
		return &templates.RestoreConfirm{What: "off-site copy of " + at, URL: copyURL(id, a.name) + "/restore", AskPassphrase: a.passphrase}
	}
	return &templates.RestoreConfirm{What: "backup of " + at, URL: serverURL(id) + "/backups/" + a.name.String() + "/restore"}
}

// serverBackups is the page of a server's backups, or for htmx only their block.
func (p *pages) serverBackups(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Vary", "HX-Request")
	if srv, ok := p.server(w, r); ok {
		p.renderBackups(w, r, http.StatusOK, srv, backupsNotes{})
	}
}

// belowHead is on the address of a backup that is asked for by key on any of a server's
// pages: there htmx gets only how it goes, for below the head.
const belowHead = "?on=head"

// renderBackups writes srv's backups with status and what the notes say: the whole
// page, or for htmx their block or what is below the head of another.
func (p *pages) renderBackups(w http.ResponseWriter, r *http.Request, status int, srv panel.Server, notes backupsNotes) {
	b, err := p.panel.Backups(r.Context(), actor(r), srv.ID)
	if refused(w, r, err) {
		return
	}
	htmx := r.Header.Get("HX-Request") == "true"
	if htmx && r.URL.Query().Get("on") == "head" {
		if err != nil {
			p.log.Warn("news of a backup", "server_id", srv.ID, "err", err)
		}
		p.render(w, r, templates.BackupNews(backupNews(actor(r), srv, b, err, notes.list)))
		return
	}
	v := p.backupsOf(r, srv, b, err, notes.list)
	if htmx {
		p.render(w, r, templates.Backups(v))
		return
	}
	r = shownAt(r, serverURL(srv.ID)+"/backups") // the schedule's form posts to the settings
	page := templates.BackupsPage{Server: p.head(r, srv), Backups: v}
	if panel.Can(actor(r), srv.Role, panel.RoleOwner) {
		page.Schedule = new(settingsView(srv, notes.schedule))
		if v.Offsite {
			page.Copying, page.CopyingNotice = copyingView(srv), notes.copying
		}
	}
	p.frame.page(w, r, status, templates.BackupsTab(page))
}

// backupsOf is backupsView with the off-site copies, for the user of r, and
// with a failure's cause logged.
func (p *pages) backupsOf(r *http.Request, srv panel.Server, b nodeapi.Backups, err error, note backupNote) templates.BackupsView {
	var copies panel.Copies
	if err != nil {
		p.log.Warn("server backups", "server_id", srv.ID, "err", err)
	} else {
		var copiesErr error
		if copies, copiesErr = p.panel.Copies(r.Context(), actor(r), srv.ID); copiesErr != nil {
			p.log.Warn("off-site copies", "server_id", srv.ID, "err", copiesErr)
			note.err = cmp.Or(note.err, "Off-site copies are not available right now.")
		}
	}
	return backupsView(actor(r), srv, b, copies, err, note)
}

// backupsView is srv's backups block for by, from the node's backups b and
// their off-site copies, or its failure if err is set, with note. Backing up is offered while the
// node runs no task and the server's state allows it, and Restore while
// no process uses the world. The template offers Download, Restore and
// Delete only to owners.
func backupsView(by panel.Actor, srv panel.Server, b nodeapi.Backups, copies panel.Copies, err error, note backupNote) templates.BackupsView {
	base := serverURL(srv.ID) + "/backups"
	v := templates.BackupsView{URL: base, Notice: note.notice, Error: note.err, Owner: panel.Can(by, srv.Role, panel.RoleOwner)}
	if err != nil {
		v.Error = "Backups are not available right now."
		return v
	}
	idle := b.Task == nodeapi.TaskNone
	v.Refresh, v.Task = stateEvent+" from:body", taskLine(b.Task)
	switch {
	case !idle:
		v.Refresh = "every 2s, " + v.Refresh
	case len(copies.Waiting) > 0:
		v.Refresh = "every 30s, " + v.Refresh
	}
	v.CanBackUp = idle && srv.State.CanBackUp()
	v.Last, v.LastFailed = lastLine(b.Last), b.Last.Failed
	v.Offsite, v.Rows = copies.On, backupRows(srv, b, copies)
	if note.confirm != nil {
		v.Confirm = note.confirm.view(srv.ID)
	}
	return v
}

// backupNews is what a backup asked for by key says of itself. It is asked for again only
// while a task runs, and how the last one ended is only said after that: before, that was
// another one.
func backupNews(by panel.Actor, srv panel.Server, b nodeapi.Backups, err error, note backupNote) templates.BackupsView {
	v := backupsView(by, srv, b, panel.Copies{}, err, note)
	v.URL, v.Refresh = v.URL+belowHead, ""
	if v.Task != "" {
		v.Refresh = "every 2s"
	}
	if v.Task != "" || v.Error != "" {
		v.Last = ""
	}
	return v
}

// endedLabel is how the end of a task is timed on the page.
const endedLabel = "2006-01-02 15:04 UTC"

// taskTexts say what a task is doing, and before the time, how it ended.
var taskTexts = map[nodeapi.Task]struct{ doing, done, failed string }{
	nodeapi.TaskBackup:  {doing: "Backing up...", done: "Backed up", failed: "The last backup failed,"},
	nodeapi.TaskRestore: {doing: "Restoring a backup...", failed: "The last restore failed,"},
	nodeapi.TaskInstall: {doing: "Installing...", done: "Installed", failed: "The last install failed,"},
	nodeapi.TaskContent: {doing: "Downloading from Modrinth...", done: "Added from Modrinth", failed: "The last download from Modrinth failed,"},
	nodeapi.TaskPack:    {doing: "Updating the modpack...", done: "Updated the modpack", failed: "The last update of the modpack failed,"},
	nodeapi.TaskDelete:  {doing: "Deleting the server...", done: "Deleted", failed: "The last delete failed,"},
}

// lastLine says how a server's last task ended, if one has.
func lastLine(l nodeapi.LastTask) string {
	text := taskTexts[l.Task]
	how := text.done
	switch {
	case l.Task == nodeapi.TaskNone:
		return ""
	case l.Failed:
		how = text.failed
	case l.Task == nodeapi.TaskRestore && l.Backup == (nodeapi.BackupName{}):
		how = "Restored an off-site copy,"
	case l.Task == nodeapi.TaskRestore:
		how = "Restored the backup of " + l.Backup.At().Format(backupLabel) + ","
	}
	return how + " at " + l.At.UTC().Format(endedLabel) + "."
}

// taskLine says what the node is doing with a server's files.
func taskLine(t nodeapi.Task) string { return taskTexts[t].doing }

func kindLabel(k nodeapi.BackupKind) string {
	if k == nodeapi.BackupAuto {
		return "scheduled"
	}
	return "manual"
}

// backupAct does one backup action on server id, named in the path where
// it takes one, and says what it did. A task that it started needs no words: the page
// says how it goes.
type backupAct func(ctx context.Context, p Panel, by panel.Actor, id int64, name nodeapi.BackupName, form url.Values) (backupNote, error)

func backUp(ctx context.Context, p Panel, by panel.Actor, id int64, _ nodeapi.BackupName, _ url.Values) (backupNote, error) {
	return backupNote{}, p.BackUp(ctx, by, id)
}

// restoreBackup asks the user to confirm, unless the form says yes: a
// restore replaces the whole world.
func restoreBackup(ctx context.Context, p Panel, by panel.Actor, id int64, name nodeapi.BackupName, form url.Values) (backupNote, error) {
	if form.Get("confirm") != "yes" {
		return backupNote{confirm: &restoreAsk{name: name}}, nil
	}
	return backupNote{}, p.Restore(ctx, by, id, name)
}

func deleteBackup(ctx context.Context, p Panel, by panel.Actor, id int64, name nodeapi.BackupName, _ url.Values) (backupNote, error) {
	return backupNote{notice: "Deleted the backup of " + name.At().Format(backupLabel) + "."}, p.DeleteBackup(ctx, by, id, name)
}

// backupAction does act on the server in the path and answers with the
// backups block (htmx) or their page, with what act did or why it
// failed. A refusal gets a bare 403 or 404, as does a name that is not a
// backup's.
func (p *pages) backupAction(verb string, act backupAct) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r)
		name, named := pathBackup(r)
		if !ok || !named {
			http.NotFound(w, r)
			return
		}
		if !readForm(w, r) {
			return
		}
		by := actor(r)
		note, err := act(r.Context(), p.panel, by, id, name, r.PostForm)
		if refused(w, r, err) {
			return
		}
		if err != nil {
			p.log.Warn("backup action failed", "action", verb, "server_id", id, "err", err)
			note = backupNote{err: actionError(by, verb, err)}
		}
		p.afterBackupAction(w, r, note)
	}
}

// afterBackupAction answers with the backups of the server in the path, and
// note.
func (p *pages) afterBackupAction(w http.ResponseWriter, r *http.Request, note backupNote) {
	srv, ok := p.server(w, r)
	if !ok {
		return
	}
	// Nothing was restored yet, so this picks the answer only: the panel decides
	// who may restore.
	if note.confirm != nil && !panel.Can(actor(r), srv.Role, panel.RoleOwner) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	p.renderBackups(w, r, http.StatusOK, srv, backupsNotes{list: note})
}

// pathBackup reads the backup name in the path, if the route has one: ok
// is false only for a name that is not a backup's.
func pathBackup(r *http.Request) (name nodeapi.BackupName, ok bool) {
	raw := r.PathValue("name")
	if raw == "" {
		return nodeapi.BackupName{}, true
	}
	name, err := nodeapi.ParseBackupName(raw)
	return name, err == nil
}

// download sends a backup as a gzipped tar, to be saved, never shown. It
// holds everything in the server's directory, so it is never cached.
func (p *pages) download(w http.ResponseWriter, r *http.Request) {
	name, named := pathBackup(r)
	if !named {
		http.NotFound(w, r)
		return
	}
	srv, ok := p.server(w, r)
	if !ok {
		return
	}
	backup, err := p.panel.OpenBackup(r.Context(), actor(r), srv.ID, name)
	switch {
	case refused(w, r, err):
		return
	case errors.Is(err, nodeapi.ErrNoBackup):
		http.NotFound(w, r)
		return
	case err != nil:
		internalError(w, r, p.log, err)
		return
	}
	defer func() { _ = backup.Close() }()
	h := w.Header()
	h.Set("Content-Type", "application/gzip")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": srv.Name + "-" + name.String() + ".tar.gz"}))
	h.Set("Cache-Control", "no-store")
	if _, err := io.Copy(w, backup); err != nil {
		p.log.Warn("download a backup", "server_id", srv.ID, "backup", name.String(), "err", err)
	}
}
