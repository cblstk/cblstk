package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// The file forms' fields, and the query's.
const (
	fieldPath    = "path"
	fieldTo      = "to"
	fieldFile    = "file"
	fieldReplace = "replace"
	fieldSum     = "sum"
	fieldCRLF    = "crlf"
	fieldContent = "content"
	fieldStay    = "stay" // after saving, back to the editor
)

// maxEditForm caps the editor's form: a file of panel.MaxTextBytes, every
// byte of it a line end that takes six bytes in a form.
const maxEditForm = 6*panel.MaxTextBytes + 16<<10

// fileModified is how a file's time is shown.
const fileModified = "2006-01-02 15:04 UTC"

// filesNote is what the last change to a server's files did, and why it
// failed: some of an upload's files can be done before one fails.
type filesNote struct {
	notice string
	err    string
}

// owned loads the server in the path for a user who may see its files. It
// answers anyone else itself, before a large form of theirs is read; the
// panel decides again on every request to it.
func (p *pages) owned(w http.ResponseWriter, r *http.Request) (panel.Server, bool) {
	srv, ok := p.server(w, r)
	if !ok {
		return srv, false
	}
	if !panel.Can(actor(r), srv.Role, panel.RoleOwner) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return srv, false
	}
	return srv, true
}

// ownedPath is owned with the path in the query, which must be one.
func (p *pages) ownedPath(w http.ResponseWriter, r *http.Request) (panel.Server, nodeapi.FilePath, bool) {
	srv, ok := p.owned(w, r)
	if !ok {
		return srv, nodeapi.FilePath{}, false
	}
	name, err := nodeapi.ParseFilePath(r.URL.Query().Get(fieldPath))
	if err != nil {
		http.NotFound(w, r)
		return srv, name, false
	}
	return srv, name, true
}

// ownedForm is owned with the path in the form, of at most limit bytes.
func (p *pages) ownedForm(w http.ResponseWriter, r *http.Request, limit int64) (panel.Server, nodeapi.FilePath, bool) {
	srv, ok := p.owned(w, r)
	if !ok || !readFormOf(w, r, limit) {
		return srv, nodeapi.FilePath{}, false
	}
	name, err := nodeapi.ParseFilePath(r.PostForm.Get(fieldPath))
	if err != nil {
		http.NotFound(w, r)
		return srv, name, false
	}
	return srv, name, true
}

// filesURL is the address of a files page of server id about name.
func filesURL(id int64, page string, name nodeapi.FilePath) string {
	u := serverURL(id) + "/files" + page
	if name.IsRoot() {
		return u
	}
	return u + "?" + url.Values{fieldPath: {name.String()}}.Encode()
}

func (p *pages) serverFiles(w http.ResponseWriter, r *http.Request) {
	if srv, dir, ok := p.ownedPath(w, r); ok {
		p.renderFiles(w, r, http.StatusOK, srv, dir, filesNote{})
	}
}

// fileError is the status and the message for a file request that failed:
// what the user can act on, or that it is in the log.
func (p *pages) fileError(srv panel.Server, what string, err error) (int, string) {
	message, ok := panel.Refusal(err)
	if !ok {
		p.log.Warn("server files", "action", what, "server_id", srv.ID, "err", err)
		return http.StatusInternalServerError, "Could not " + what + ": internal error."
	}
	status := http.StatusConflict
	if errors.Is(err, nodeapi.ErrNoFile) {
		status = http.StatusNotFound
	}
	return status, "Could not " + what + ": " + message + "."
}

// renderFiles writes the page of srv's folder dir with status, or that of
// why there is no list.
func (p *pages) renderFiles(w http.ResponseWriter, r *http.Request, status int, srv panel.Server, dir nodeapi.FilePath, note filesNote) {
	l, err := p.panel.Files(r.Context(), actor(r), srv.ID, dir)
	if refused(w, r, err) {
		return
	}
	page := filesPage(srv, dir, l, note)
	page.Server = p.head(r, srv)
	if err != nil {
		listStatus, message := p.fileError(srv, "list the folder", err)
		status = max(status, listStatus)
		page.Error, page.Empty = strings.TrimSpace(page.Error+" "+message), ""
	}
	p.frame.page(w, r, status, templates.Files(page))
}

func filesPage(srv panel.Server, dir nodeapi.FilePath, l nodeapi.FileList, note filesNote) templates.FilesPage {
	page := templates.FilesPage{
		Trail: trail(srv, dir),
		Empty: "This folder is empty.", Running: srv.State.Active(), Notice: note.notice, Error: note.err,
		Path: dir.String(), UploadURL: filesURL(srv.ID, "/upload", dir), FolderURL: filesURL(srv.ID, "/folder", nodeapi.FilePath{}),
	}
	if dir.IsRoot() {
		page.Empty = "No files yet: the server gets them when it first starts. What you add now stays."
		if left := panel.Leftovers(srv, l); len(left) > 0 {
			page.Leftovers = &templates.CleanUpView{URL: filesURL(srv.ID, "/cleanup", nodeapi.FilePath{}), Names: left}
		}
	}
	if l.More {
		page.More = fmt.Sprintf("Only the first %d are shown.", len(l.Entries))
	}
	for _, e := range l.Entries {
		page.Rows = append(page.Rows, fileRow(srv.ID, dir, e))
	}
	return page
}

// trail links every folder from srv's own down to dir.
func trail(srv panel.Server, dir nodeapi.FilePath) []templates.Link {
	var links []templates.Link
	for ; !dir.IsRoot(); dir = dir.Dir() {
		links = append(links, templates.Link{Label: dir.Name(), URL: filesURL(srv.ID, "", dir)})
	}
	links = append(links, folderLink(srv, dir))
	slices.Reverse(links)
	return links
}

// folderLink links srv's folder dir, named by its path.
func folderLink(srv panel.Server, dir nodeapi.FilePath) templates.Link {
	l := templates.Link{Label: dir.String(), URL: filesURL(srv.ID, "", dir)}
	if dir.IsRoot() {
		l.Label = "Files"
	}
	return l
}

// binaries are the endings of files nobody edits as text.
var binaries = []string{".jar", ".zip", ".gz", ".mca", ".mcc", ".dat", ".dat_old", ".nbt", ".png", ".db", ".lock"}

// editorModes are what the editor knows to colour, by the ending of a file's name. Each has
// a mode-*.js in web/static/vendor/ace.
var editorModes = map[string]string{
	".json": "json", ".json5": "json", ".mcmeta": "json", ".yml": "yaml", ".yaml": "yaml", ".toml": "toml", ".properties": "properties",
}

// fileRow is the line of e, an entry of the folder dir in server id, with
// what it offers. A name cblstk doesn't allow offers nothing.
func fileRow(id int64, dir nodeapi.FilePath, e nodeapi.FileEntry) templates.FileRow {
	row := templates.FileRow{Name: e.Name, Modified: e.ModTime.UTC().Format(fileModified)}
	name, err := dir.Join(e.Name)
	if err != nil || strings.ContainsRune(e.Name, utf8.RuneError) {
		return row
	}
	row.ItemURL = filesURL(id, "/item", name)
	switch e.Kind {
	case nodeapi.KindFolder:
		row.OpenURL = filesURL(id, "", name)
	case nodeapi.KindFile:
		row.Size, row.DownloadURL = fileSize(e.Size), filesURL(id, "/download", name)
		if e.Size <= panel.MaxTextBytes && !slices.Contains(binaries, strings.ToLower(path.Ext(e.Name))) {
			row.EditURL = filesURL(id, "/edit", name)
		}
	}
	return row
}

// fileSize is formatBytes for files, most of which are small.
func fileSize(b int64) string {
	switch {
	case b < 1<<10:
		return fmt.Sprintf("%d B", b)
	case b < 1<<20:
		return fmt.Sprintf("%.1f KiB", float64(b)/(1<<10))
	}
	return formatBytes(b)
}

func (p *pages) editFile(w http.ResponseWriter, r *http.Request) {
	if srv, name, ok := p.ownedPath(w, r); ok {
		p.renderEditor(w, r, srv, name)
	}
}

// renderEditor writes the page with the file name as it is now.
func (p *pages) renderEditor(w http.ResponseWriter, r *http.Request, srv panel.Server, name nodeapi.FilePath) {
	t, err := p.panel.OpenText(r.Context(), actor(r), srv.ID, name)
	if refused(w, r, err) {
		return
	}
	if err != nil {
		status, message := p.fileError(srv, "edit "+name.String(), err)
		p.renderFiles(w, r, status, srv, name.Dir(), filesNote{err: message})
		return
	}
	page := editPage(srv, name, t)
	page.Server = p.head(r, srv)
	p.frame.page(w, r, http.StatusOK, templates.FileEdit(page))
}

func editPage(srv panel.Server, name nodeapi.FilePath, t panel.Text) templates.FileEditPage {
	page := templates.FileEditPage{
		Folder: folderLink(srv, name.Dir()),
		Path:   name.String(), Content: t.Content, Sum: t.Sum, URL: filesURL(srv.ID, "/edit", nodeapi.FilePath{}), Running: srv.State.Active(),
		Mode: editorModes[strings.ToLower(path.Ext(name.String()))],
	}
	if t.CRLF {
		page.CRLF = "1"
	}
	return page
}

// saveFile saves the editor's form. What can't be saved comes back as
// typed.
func (p *pages) saveFile(w http.ResponseWriter, r *http.Request) {
	srv, name, ok := p.ownedForm(w, r, maxEditForm)
	if !ok {
		return
	}
	t := panel.Text{Content: r.PostForm.Get(fieldContent), Sum: r.PostForm.Get(fieldSum), CRLF: r.PostForm.Get(fieldCRLF) == "1"}
	err := p.panel.SaveText(r.Context(), actor(r), srv.ID, name, t)
	if refused(w, r, err) {
		return
	}
	if err != nil {
		status, message := p.fileError(srv, "save it", err)
		page := editPage(srv, name, t)
		page.Server, page.Error = p.head(r, srv), message
		if errors.Is(err, nodeapi.ErrFileChanged) {
			page.Error += " Your text is still here: copy what you need."
			page.AgainURL = filesURL(srv.ID, "/edit", name)
		}
		p.frame.page(w, r, status, templates.FileEdit(page))
		return
	}
	if r.PostForm.Has(fieldStay) {
		p.renderEditor(w, r, srv, name)
		return
	}
	p.renderFiles(w, r, http.StatusOK, srv, name.Dir(), filesNote{notice: "Saved " + name.String() + "."})
}

func (p *pages) fileItem(w http.ResponseWriter, r *http.Request) {
	srv, name, ok := p.ownedPath(w, r)
	if !ok {
		return
	}
	if name.IsRoot() {
		http.NotFound(w, r)
		return
	}
	p.frame.page(w, r, http.StatusOK, templates.FileItem(templates.FileItemPage{
		Server: p.head(r, srv), Folder: folderLink(srv, name.Dir()), Path: name.String(),
		MoveURL: filesURL(srv.ID, "/move", nodeapi.FilePath{}), RemoveURL: filesURL(srv.ID, "/remove", nodeapi.FilePath{}),
	}))
}

// finish writes the page of srv's folder dir after a change: done, or what
// could not be done because of err.
func (p *pages) finish(w http.ResponseWriter, r *http.Request, srv panel.Server, dir nodeapi.FilePath, done, what string, err error) {
	if refused(w, r, err) {
		return
	}
	status, note := http.StatusOK, filesNote{notice: done}
	if err != nil {
		note.notice = ""
		status, note.err = p.fileError(srv, what, err)
	}
	p.renderFiles(w, r, status, srv, dir, note)
}

func (p *pages) makeFolder(w http.ResponseWriter, r *http.Request) {
	srv, dir, ok := p.ownedForm(w, r, maxForm)
	if !ok {
		return
	}
	name := r.PostForm.Get(fieldName)
	folder, err := dir.Join(name)
	if err == nil {
		err = p.panel.MakeDir(r.Context(), actor(r), srv.ID, folder)
	}
	p.finish(w, r, srv, dir, "Made the folder "+name+".", "make the folder", err)
}

func (p *pages) moveFile(w http.ResponseWriter, r *http.Request) {
	srv, from, ok := p.ownedForm(w, r, maxMoveForm)
	if !ok {
		return
	}
	dir := from.Dir()
	to, err := nodeapi.ParseFilePath(strings.Trim(r.PostForm.Get(fieldTo), "/"))
	if err == nil {
		err = p.panel.MoveFile(r.Context(), actor(r), srv.ID, from, to)
	}
	if err == nil {
		dir = to.Dir()
	}
	p.finish(w, r, srv, dir, "Renamed "+from.String()+" to "+to.String()+".", "rename "+from.String(), err)
}

// maxMoveForm caps the form with two paths, percent-encoded.
const maxMoveForm = 8 << 10

func (p *pages) removeFile(w http.ResponseWriter, r *http.Request) {
	srv, name, ok := p.ownedForm(w, r, maxForm)
	if !ok {
		return
	}
	err := p.panel.RemoveFile(r.Context(), actor(r), srv.ID, name)
	p.finish(w, r, srv, name.Dir(), "Deleted "+name.String()+".", "delete "+name.String(), err)
}

func (p *pages) cleanUpFiles(w http.ResponseWriter, r *http.Request) {
	srv, ok := p.owned(w, r)
	if !ok {
		return
	}
	err := p.panel.CleanUp(r.Context(), actor(r), srv.ID)
	p.finish(w, r, srv, nodeapi.FilePath{}, "Deleted what upgrades had left.", "clean up", err)
}
