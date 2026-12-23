package web

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

const (
	// transferIdle is how long a browser may take for the next part of a
	// file. Meanwhile the server's files are busy for everyone.
	transferIdle = time.Minute
	// maxDrain is how much of a refused upload is still read. A browser
	// shows the answer only once it has sent everything.
	maxDrain = 2 << 30
	// maxField caps a field of the upload form.
	maxField = 16
)

// idleBody reads a request's body, and gives each read transferIdle. Once
// the body ends there is no limit: the server goes on reading the connection
// to notice that the browser left, and would take a timeout for that.
type idleBody struct {
	io.ReadCloser
	conn *http.ResponseController
}

func (b idleBody) Read(p []byte) (int, error) {
	_ = b.conn.SetReadDeadline(time.Now().Add(transferIdle)) // only a test's connection can't
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		_ = b.conn.SetReadDeadline(time.Time{})
	}
	return n, err
}

// idleWriter writes a response, and gives each write transferIdle.
type idleWriter struct {
	w    io.Writer
	conn *http.ResponseController
}

func (i idleWriter) Write(p []byte) (int, error) {
	_ = i.conn.SetWriteDeadline(time.Now().Add(transferIdle))
	return i.w.Write(p)
}

// downloadFile sends a file to be saved. It is never shown: a page someone
// uploaded would otherwise run as the panel's own.
func (p *pages) downloadFile(w http.ResponseWriter, r *http.Request) {
	srv, name, ok := p.ownedPath(w, r)
	if !ok {
		return
	}
	conn := http.NewResponseController(w)
	defer func() { _ = conn.SetWriteDeadline(time.Time{}) }() // the connection serves other requests
	begun := false
	err := p.panel.Download(r.Context(), actor(r), srv.ID, name, func(size int64) (io.Writer, error) {
		begun = true
		h := w.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name.Name()}))
		h.Set("Content-Length", strconv.FormatInt(size, 10))
		h.Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		return idleWriter{w: w, conn: conn}, nil
	})
	switch {
	case err == nil:
	case begun: // the browser sees that the end is missing
		p.log.Warn("download a file", "server_id", srv.ID, "path", name.String(), "err", err)
	case !refused(w, r, err):
		status, message := p.fileError(srv, "download "+name.String(), err)
		p.renderFiles(w, r, status, srv, name.Dir(), filesNote{err: message})
	}
}

// uploadFiles writes the files of the upload form into the folder in the
// query, one after another as they come: none is kept in memory or in a
// file of the panel's. The first that fails ends it.
func (p *pages) uploadFiles(w http.ResponseWriter, r *http.Request) {
	srv, dir, ok := p.ownedPath(w, r)
	if !ok {
		return
	}
	conn := http.NewResponseController(w)
	r.Body = idleBody{ReadCloser: r.Body, conn: conn}
	parts, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	done, failed, err := p.upload(r, srv, dir, parts)
	_, _ = io.CopyN(io.Discard, r.Body, maxDrain) // what a refused one still sends
	if refused(w, r, err) {
		return
	}
	status, note := http.StatusOK, filesNote{}
	if len(done) > 0 {
		note.notice = "Uploaded " + strings.Join(done, ", ") + "."
	}
	switch {
	case errors.Is(err, errBadUpload):
		status, note.err = http.StatusBadRequest, "The upload was cut short."
	case err != nil:
		status, note.err = p.fileError(srv, "upload "+failed, err)
	case len(done) == 0:
		status, note.err = http.StatusBadRequest, "Choose a file first."
	}
	p.renderFiles(w, r, status, srv, dir, note)
}

// errBadUpload is an upload form that ends too soon, or is none.
var errBadUpload = errors.New("bad upload")

// upload writes the files in parts into srv's folder dir. It returns the
// names of those written, and of the one that failed.
func (p *pages) upload(r *http.Request, srv panel.Server, dir nodeapi.FilePath, parts *multipart.Reader) (done []string, failed string, err error) {
	replace := false
	for {
		part, err := parts.NextPart()
		if err == io.EOF { // wrapped, it is a form that was cut short
			return done, "", nil
		}
		if err != nil {
			return done, "", errors.Join(errBadUpload, err)
		}
		switch name := part.FileName(); {
		case part.FormName() == fieldReplace:
			if replace, err = isYes(part); err != nil {
				return done, "", err
			}
		case part.FormName() == fieldFile && name != "":
			if err := p.uploadFile(r, srv, dir, name, replace, part); err != nil {
				return done, name, err
			}
			done = append(done, name)
		}
	}
}

// isYes reads a checkbox of the upload form.
func isYes(part io.Reader) (bool, error) {
	value, err := io.ReadAll(io.LimitReader(part, maxField))
	if err != nil {
		return false, errors.Join(errBadUpload, err)
	}
	return string(value) == "yes", nil
}

// uploadFile writes content as the file name in srv's folder dir.
func (p *pages) uploadFile(r *http.Request, srv panel.Server, dir nodeapi.FilePath, name string, replace bool, content io.Reader) error {
	target, err := dir.Join(name)
	if err != nil {
		return err
	}
	return p.panel.Upload(r.Context(), actor(r), srv.ID, target, replace, content)
}
