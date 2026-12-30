package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// backupRows lists srv's backups and those of which only the off-site copy is
// left, newest first.
func backupRows(srv panel.Server, b nodeapi.Backups, copies panel.Copies) []templates.BackupRow {
	here, there := map[nodeapi.BackupName]bool{}, map[nodeapi.BackupName]bool{}
	list := slices.Clone(b.List)
	for _, backup := range list {
		here[backup.Name] = true
	}
	for _, c := range copies.List {
		there[c.Backup()] = true
		if !here[c.Backup()] {
			list = append(list, nodeapi.Backup{Name: c.Backup(), Size: c.Size})
		}
	}
	slices.SortStableFunc(list, func(x, y nodeapi.Backup) int {
		return cmp.Or(y.Name.At().Compare(x.Name.At()), cmp.Compare(x.Name.Kind(), y.Name.Kind()))
	})
	var rows []templates.BackupRow
	for _, backup := range list {
		row := templates.BackupRow{
			Label: backup.Name.At().Format(backupLabel), Kind: kindLabel(backup.Name.Kind()), Size: formatBytes(backup.Size),
			CanRestore: b.Task == nodeapi.TaskNone && srv.State.CanRestore(),
		}
		if here[backup.Name] {
			row.DownloadURL = serverURL(srv.ID) + "/backups/" + backup.Name.String()
			row.RestoreURL, row.DeleteURL = row.DownloadURL+"/restore", row.DownloadURL+"/delete"
		}
		if there[backup.Name] {
			url := copyURL(srv.ID, backup.Name)
			row.RestoreCopyURL, row.DeleteCopyURL = url+"/restore", url+"/delete"
		}
		row.DeleteAsk, row.DeleteCopyAsk = deleteAsks(here[backup.Name], there[backup.Name])
		if copies.On {
			row.Offsite = copyState(here[backup.Name], there[backup.Name], slices.Contains(copies.Waiting, backup.Name))
		}
		rows = append(rows, row)
	}
	return rows
}

func copyURL(id int64, name nodeapi.BackupName) string {
	return serverURL(id) + "/copies/" + name.String()
}

// deleteAsks are the questions before a backup or its off-site copy is deleted: what
// is left of it then.
func deleteAsks(here, there bool) (backup, offsiteCopy string) {
	backup, offsiteCopy = "Delete this backup for good?", "Delete this off-site copy for good? The backup on this machine is gone already."
	if there {
		backup = "Delete this backup from this machine? Its off-site copy stays."
	}
	if here {
		offsiteCopy = "Delete the off-site copy? The backup on this machine stays, and isn't copied again."
	}
	return backup, offsiteCopy
}

// copyState says of a backup if it is off-site too.
func copyState(here, there, waiting bool) string {
	switch {
	case there && !here:
		return "copy only"
	case there:
		return "copied"
	case waiting:
		return "waiting"
	}
	return "not copied"
}

// restoreCopy is restoreBackup of an off-site copy. It asks for the passphrase
// only if the one that is stored doesn't fit.
func restoreCopy(ctx context.Context, p Panel, by panel.Actor, id int64, name nodeapi.BackupName, form url.Values) (backupNote, error) {
	ask := restoreAsk{name: name, copy: true}
	if form.Get("confirm") != "yes" {
		return backupNote{confirm: &ask}, nil
	}
	err := p.RestoreCopy(ctx, by, id, name, form.Get(fieldPassphrase))
	if errors.Is(err, offsite.ErrPassphrase) {
		ask.passphrase = true
		return backupNote{confirm: &ask, err: "The copy was made with another passphrase. Type that one."}, nil
	}
	return backupNote{notice: "Restoring the off-site copy of " + name.At().Format(backupLabel) + "."}, err
}

func deleteCopy(ctx context.Context, p Panel, by panel.Actor, id int64, name nodeapi.BackupName, _ url.Values) (backupNote, error) {
	return backupNote{notice: "Deleted the off-site copy of " + name.At().Format(backupLabel) + "."}, p.DeleteCopy(ctx, by, id, name)
}

// copyingView is the button that turns copying srv's backups on or off.
func copyingView(srv panel.Server) *templates.SwitchView {
	v := &templates.SwitchView{URL: serverURL(srv.ID) + "/offsite", Field: fieldOn, Value: strconv.FormatBool(!srv.Offsite)}
	if srv.Offsite {
		v.Text, v.Button, v.Icon = "Every finished backup is also copied off-site, encrypted.", "Don't copy", templates.IconOff
	} else {
		v.Text, v.Button, v.Icon = "Backups are not copied off-site.", "Copy off-site", templates.IconOn
	}
	return v
}

// switchCopying turns copying the backups of the server in the path on or off,
// as the form says.
func (p *pages) switchCopying(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	on, err := strconv.ParseBool(r.PostForm.Get(fieldOn))
	if err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if err := p.panel.SwitchCopying(r.Context(), actor(r), id, on); err != nil {
		fail(w, r, p.log, err)
		return
	}
	srv, ok := p.server(w, r)
	if !ok {
		return
	}
	notice := "Backups of this server are no longer copied off-site. The copies that are there stay."
	if on {
		notice = "Backups of this server are copied off-site now."
	}
	p.renderBackups(w, r, http.StatusOK, srv, backupNote{}, settingsNote{notice: notice})
}
