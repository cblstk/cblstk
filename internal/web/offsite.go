package web

import (
	"cmp"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

const (
	offsiteURL = "/admin/offsite"
	olderURL   = offsiteURL + "/older"
)

// The fields of the forms about off-site backups; the storage's address is
// fieldAddress, an SFTP machine's port fieldPort, and the code of one that was
// found fieldCode.
const (
	fieldStorage    = "storage" // in the page's address: the kind whose form is open
	fieldRegion     = "region"
	fieldBucket     = "bucket"
	fieldKey        = "key"
	fieldSecret     = "secret"
	fieldHost       = "host"
	fieldFolder     = "folder"
	fieldLogin      = "user"
	fieldPassword   = "password"
	fieldPassphrase = "passphrase"
	fieldAgain      = "again" // the passphrase once more
	fieldCopyKeep   = "keep"
	fieldCopy       = "copy"   // an older copy
	fieldInto       = "server" // the server to restore it into
)

// What the forms for a storage begin with: the region that Cloudflare R2 has
// everywhere, SSH's port, and as many copies as a server keeps of its scheduled
// backups.
const (
	defaultRegion   = "auto"
	defaultPort     = "22"
	defaultCopyKeep = 7
)

// storageKinds are the kinds of storage there are, the first of them open unless one is
// set up or asked for.
var storageKinds = []offsite.Kind{offsite.S3, offsite.SFTP, offsite.WebDAV}

var errPassphrases = errors.New("the two passphrases are not the same")

// offsites serves the pages where admins set where backups are copied to, and
// find the copies that no server here has. As with admin, the panel decides who
// may.
type offsites struct {
	panel Panel
	log   *slog.Logger
	frame frame
}

func (o *offsites) register(private *http.ServeMux) {
	private.HandleFunc("GET "+offsiteURL, o.page)
	private.HandleFunc("POST "+offsiteURL, o.set(offsite.S3, func(form url.Values) (offsite.Target, error) {
		return offsite.ParseS3(form.Get(fieldAddress), form.Get(fieldRegion), form.Get(fieldBucket), form.Get(fieldKey), form.Get(fieldSecret))
	}))
	private.HandleFunc("POST "+offsiteURL+"/webdav", o.set(offsite.WebDAV, func(form url.Values) (offsite.Target, error) {
		return offsite.ParseWebDAV(form.Get(fieldAddress), form.Get(fieldLogin), form.Get(fieldPassword))
	}))
	private.HandleFunc("POST "+offsiteURL+"/sftp", o.findMachine)
	private.HandleFunc("POST "+offsiteURL+"/sftp/confirm", o.confirmMachine)
	private.HandleFunc("POST "+offsiteURL+"/change", o.change)
	private.HandleFunc("POST "+offsiteURL+"/remove", o.remove)
	private.HandleFunc("GET "+olderURL, o.older)
	private.HandleFunc("POST "+olderURL+"/restore", o.restoreOlder)
	private.HandleFunc("POST "+olderURL+"/delete", o.deleteOlder)
}

func (o *offsites) page(w http.ResponseWriter, r *http.Request) {
	kind := offsite.Kind(r.URL.Query().Get(fieldStorage))
	if kind != "" && !slices.Contains(storageKinds, kind) {
		notFound(w, r)
		return
	}
	o.render(w, r, kind, templates.OffsitePage{}, nil)
}

// set has backups copied to the storage of that kind that parse makes of the
// form.
func (o *offsites) set(kind offsite.Kind, parse func(url.Values) (offsite.Target, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !readForm(w, r) {
			return
		}
		target, err := parse(r.PostForm)
		passphrase, keep, choiceErr := copyChoices(r.PostForm)
		if err == nil {
			err = choiceErr
		}
		if err == nil {
			err = o.panel.SetOffsite(r.Context(), actor(r), target, passphrase, keep)
		}
		page := templates.OffsitePage{Notice: copiedTo(target.String())}
		if err != nil {
			page.Storage = typedStorage(kind, r.PostForm)
			page.Keep.Value = r.PostForm.Get(fieldCopyKeep)
		}
		o.render(w, r, kind, page, err)
	}
}

func copiedTo(place string) string {
	return "Backups are copied to " + place + " now. A small test file got there and back."
}

// findMachine asks the machine in the form for its key, which an admin then
// confirms.
func (o *offsites) findMachine(w http.ResponseWriter, r *http.Request) {
	if !readForm(w, r) {
		return
	}
	form := r.PostForm
	page := templates.OffsitePage{Storage: typedStorage(offsite.SFTP, form)}
	target, err := offsite.ParseSFTP(form.Get(fieldHost), form.Get(fieldPort), form.Get(fieldLogin), form.Get(fieldFolder), form.Get(fieldPassword))
	if err == nil {
		var found panel.OffsiteMachine
		if found, err = o.panel.FindOffsiteMachine(r.Context(), actor(r), target); err == nil {
			page.Machine = foundView(found)
		}
	}
	o.render(w, r, offsite.SFTP, page, err)
}

// confirmMachine has backups copied to the machine that was found. If that
// fails, the page still asks about it.
func (o *offsites) confirmMachine(w http.ResponseWriter, r *http.Request) {
	if !readForm(w, r) {
		return
	}
	code := r.PostForm.Get(fieldCode)
	found, err := o.panel.OffsiteMachine(actor(r), code)
	if err != nil {
		o.render(w, r, offsite.SFTP, templates.OffsitePage{}, err)
		return
	}
	passphrase, keep, err := copyChoices(r.PostForm)
	if err == nil {
		err = o.panel.ConfirmOffsiteMachine(r.Context(), actor(r), code, passphrase, keep)
	}
	page := templates.OffsitePage{Notice: copiedTo(found.Place)}
	if err != nil {
		page.Machine = foundView(found)
		page.Keep.Value = r.PostForm.Get(fieldCopyKeep)
	}
	o.render(w, r, offsite.SFTP, page, err)
}

func foundView(m panel.OffsiteMachine) *templates.OffsiteMachine {
	return &templates.OffsiteMachine{Code: m.Code, Place: m.Place, Fingerprint: m.Fingerprint, KeyLine: m.KeyLine}
}

// typedStorage is what was typed in the form for a storage of that kind.
func typedStorage(kind offsite.Kind, form url.Values) templates.StorageFields {
	switch kind {
	case offsite.SFTP:
		return templates.StorageFields{SFTP: &templates.SFTPFields{Host: form.Get(fieldHost), Port: form.Get(fieldPort), User: form.Get(fieldLogin), Folder: form.Get(fieldFolder)}}
	case offsite.WebDAV:
		return templates.StorageFields{WebDAV: &templates.WebDAVFields{Address: form.Get(fieldAddress), User: form.Get(fieldLogin)}}
	}
	return templates.StorageFields{S3: &templates.S3Fields{Address: form.Get(fieldAddress), Region: form.Get(fieldRegion), Bucket: form.Get(fieldBucket), Key: form.Get(fieldKey)}}
}

// storageFields is what the form for that kind of storage begins with: the storage
// that is set up, if it is of that kind, or else what most need.
func storageFields(kind offsite.Kind, t panel.OffsiteTarget) templates.StorageFields {
	if t.Kind != kind {
		t = panel.OffsiteTarget{Region: defaultRegion}
		if kind == offsite.SFTP {
			t.Address = net.JoinHostPort("", defaultPort)
		}
	}
	switch kind {
	case offsite.SFTP:
		host, port, _ := net.SplitHostPort(t.Address) // ParseSFTP joined them
		return templates.StorageFields{SFTP: &templates.SFTPFields{Host: host, Port: port, User: t.Username, Folder: t.Folder}}
	case offsite.WebDAV:
		return templates.StorageFields{WebDAV: &templates.WebDAVFields{Address: t.Address, User: t.Username}}
	}
	return templates.StorageFields{S3: &templates.S3Fields{Address: t.Address, Region: t.Region, Bucket: t.Folder, Key: t.Username}}
}

// storageTabs lead to the form for each kind of storage, of which open is shown.
func storageTabs(open offsite.Kind) []templates.Tab {
	var list []templates.Tab
	for _, k := range storageKinds {
		list = append(list, templates.Tab{Link: templates.Link{Label: storageKind(k), URL: offsiteURL + "?" + fieldStorage + "=" + string(k)}, Current: k == open})
	}
	return list
}

func storageKind(k offsite.Kind) string {
	switch k {
	case offsite.SFTP:
		return "SFTP"
	case offsite.WebDAV:
		return "WebDAV"
	}
	return "S3"
}

// change stores another passphrase, another number of copies to keep, or both.
func (o *offsites) change(w http.ResponseWriter, r *http.Request) {
	if !readForm(w, r) {
		return
	}
	passphrase, keep, err := copyChoices(r.PostForm)
	if err == nil {
		err = o.panel.ChangeOffsite(r.Context(), actor(r), passphrase, keep)
	}
	page := templates.OffsitePage{Notice: "Saved."}
	if err != nil {
		page.Keep.Value = r.PostForm.Get(fieldCopyKeep)
	}
	o.render(w, r, "", page, err)
}

// copyChoices reads the passphrase, which is empty to keep the one there is,
// and the number of copies to keep. The panel checks them.
func copyChoices(form url.Values) (passphrase string, keep int, err error) {
	passphrase = form.Get(fieldPassphrase)
	if passphrase != form.Get(fieldAgain) {
		return "", 0, errPassphrases
	}
	keep, err = strconv.Atoi(form.Get(fieldCopyKeep))
	if err != nil {
		return "", 0, panel.ErrCopyKeep
	}
	return passphrase, keep, nil
}

func (o *offsites) remove(w http.ResponseWriter, r *http.Request) {
	err := o.panel.RemoveOffsite(r.Context(), actor(r))
	o.render(w, r, "", templates.OffsitePage{Notice: "Removed. Backups are copied nowhere. The copies stay where they are."}, err)
}

// render writes page with the storage that is set up, or, if err is not nil,
// with the status and message err calls for in place of its notice. What page
// says of the storage is what was typed. The form for that kind of storage is open, or
// with "" the one for what is set up.
func (o *offsites) render(w http.ResponseWriter, r *http.Request, kind offsite.Kind, page templates.OffsitePage, err error) {
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusOK
	if err != nil {
		var ok bool
		if status, page.Error, ok = offsiteError(err); !ok {
			fail(w, r, o.log, err)
			return
		}
		page.Notice = ""
	}
	target, err := o.panel.Offsite(r.Context(), actor(r))
	switch {
	case errors.Is(err, panel.ErrNoOffsite):
		target.Keep = defaultCopyKeep
	case err != nil:
		fail(w, r, o.log, err)
		return
	default:
		place := offsite.Target{Kind: target.Kind, Address: target.Address, Folder: target.Folder}
		page.Target = &templates.OffsiteTarget{
			Place: storageKind(target.Kind) + ", " + place.String(), Fingerprint: target.Fingerprint,
			Total: totalCopies(target.Total), Last: lastCopy(target.Last), Failed: target.Last.Problem != "",
		}
	}
	kind = cmp.Or(kind, target.Kind, storageKinds[0])
	page.Kinds = storageTabs(kind)
	if page.Storage == (templates.StorageFields{}) {
		page.Storage = storageFields(kind, target)
	}
	page.Keep.Min, page.Keep.Max = strconv.Itoa(panel.MinCopyKeep), strconv.Itoa(panel.MaxCopyKeep)
	if page.Keep.Value == "" {
		page.Keep.Value = strconv.Itoa(target.Keep)
	}
	page.MinPassphrase, page.MaxPassphrase = strconv.Itoa(panel.MinPassphrase), strconv.Itoa(panel.MaxPassphrase)
	o.frame.page(w, r, status, templates.Offsite(page))
}

// offsiteError is the status and message for what err refused; ok is false if
// it is a refusal that gets a bare answer, or a failure.
func offsiteError(err error) (status int, message string, ok bool) {
	message, ok = panel.Refusal(err)
	if errors.Is(err, errPassphrases) {
		message, ok = err.Error(), true
	}
	if !ok || errors.Is(err, panel.ErrForbidden) || errors.Is(err, panel.ErrNotFound) {
		return 0, "", false
	}
	status = http.StatusBadRequest
	switch {
	case errors.Is(err, panel.ErrStorage):
		status = http.StatusBadGateway
	case errors.Is(err, panel.ErrNoOffsite), errors.Is(err, offsite.ErrNotFound), errors.Is(err, panel.ErrMachineForgotten):
		status = http.StatusNotFound
	case errors.Is(err, nodeapi.ErrRunning), errors.Is(err, nodeapi.ErrBusy):
		status = http.StatusConflict
	}
	return status, capitalized(message) + ".", true
}

// totalCopies says how much space the copies of the servers here take.
func totalCopies(size int64) string {
	if size == 0 {
		return "There are no copies of the servers here yet."
	}
	return "The copies of the servers here take " + formatBytes(size) + "."
}

// lastCopy says how the last copy went.
func lastCopy(d panel.Delivery) templates.Sentence {
	at := timeOf(d.At, byMinute)
	switch {
	case d.At.IsZero():
		return templates.Sentence{{Text: "Nothing was copied since cblstk started or the storage was set up."}}
	case d.Problem != "":
		return sentenceWith("The last copy, on ", at, ", failed: "+d.Problem+".")
	}
	return sentenceWith("The last copy was made on ", at, ".")
}

func (o *offsites) older(w http.ResponseWriter, r *http.Request) {
	o.renderOlder(w, r, templates.OlderCopiesPage{}, nil)
}

// restoreOlder replaces the world of a server with an older copy, and goes to
// the server's backups, which say how that ends. Without a server in the form it
// asks for one, and after a wrong passphrase for the right one.
func (o *offsites) restoreOlder(w http.ResponseWriter, r *http.Request) {
	if !readForm(w, r) {
		return
	}
	by := actor(r)
	file, err := panel.ParseCopyFile(r.PostForm.Get(fieldCopy))
	if err != nil {
		o.renderOlder(w, r, templates.OlderCopiesPage{}, err)
		return
	}
	id, idErr := strconv.ParseInt(r.PostForm.Get(fieldInto), 10, 64)
	if idErr != nil {
		_, err = o.panel.Offsite(r.Context(), by) // only an admin gets as far as the question
	} else if err = o.panel.RestoreOlder(r.Context(), by, id, file, r.PostForm.Get(fieldPassphrase)); err == nil {
		http.Redirect(w, r, serverURL(id)+"/backups", http.StatusSeeOther)
		return
	}
	servers, listErr := o.panel.Servers(r.Context(), by)
	if listErr != nil {
		fail(w, r, o.log, listErr)
		return
	}
	ask := templates.OlderRestore{Copy: file.String(), Ask: copyNamed("Restore the copy of ", file, ". It replaces the whole world of the server you choose."), AskPassphrase: errors.Is(err, offsite.ErrPassphrase)}
	for _, srv := range servers {
		if srv.State.CanRestore() {
			ask.Servers = append(ask.Servers, templates.ServerChoice{ID: strconv.FormatInt(srv.ID, 10), Name: srv.Name, Chosen: idErr == nil && srv.ID == id})
		}
	}
	o.renderOlder(w, r, templates.OlderCopiesPage{Confirm: &ask}, err)
}

func (o *offsites) deleteOlder(w http.ResponseWriter, r *http.Request) {
	if !readForm(w, r) {
		return
	}
	file, err := panel.ParseCopyFile(r.PostForm.Get(fieldCopy))
	if err == nil {
		err = o.panel.DeleteOlder(r.Context(), actor(r), file)
	}
	o.renderOlder(w, r, templates.OlderCopiesPage{Notice: copyNamed("Deleted the copy of ", file, ".")}, err)
}

// copyNamed is a sentence with the name of an older copy in it: its server, and when the
// backup was made.
func copyNamed(before string, f panel.CopyFile, after string) templates.Sentence {
	return sentenceWith(before+f.Server()+" of ", timeOf(f.Backup().At(), bySecond), after)
}

// renderOlder writes page, with the list of orphaned copies unless it asks about
// one of them, or, if err is not nil, with the status and message err calls for.
func (o *offsites) renderOlder(w http.ResponseWriter, r *http.Request, page templates.OlderCopiesPage, err error) {
	w.Header().Set("Cache-Control", "no-store")
	if page.Confirm == nil {
		list, listErr := o.panel.OlderCopies(r.Context(), actor(r))
		if err == nil || errors.Is(listErr, panel.ErrForbidden) {
			err = listErr
		}
		page.Listed = listErr == nil
		page.Copies, page.Total = olderRows(list)
	}
	status := http.StatusOK
	if err != nil {
		var ok bool
		if status, page.Error, ok = offsiteError(err); !ok {
			fail(w, r, o.log, err)
			return
		}
		page.Notice = nil
	}
	o.frame.page(w, r, status, templates.OlderCopies(page))
}

// olderRows returns the rows of the copies in list, and the size of them all.
func olderRows(list []panel.Copy) (rows []templates.OlderCopyRow, total string) {
	var size int64
	for _, c := range list {
		size += c.Size
		rows = append(rows, templates.OlderCopyRow{
			Copy: c.String(), Server: c.Server(), Folder: c.Folder(), Made: timeOf(c.Backup().At(), bySecond),
			Kind: kindLabel(c.Backup().Kind()), Size: formatBytes(c.Size),
		})
	}
	return rows, formatBytes(size)
}
