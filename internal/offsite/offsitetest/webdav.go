package offsitetest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/net/webdav"
)

// WebDAV is a server with a folder, and perhaps a Nextcloud. It is an
// http.Handler, and an http.RoundTripper that needs no network.
type WebDAV struct {
	User, Password string
	Address        string // of the folder
	// Before sees every request first, and answers in its place if it returns
	// true.
	Before func(w http.ResponseWriter, r *http.Request) bool

	files   webdav.Handler // from the root of the server
	folder  string
	uploads string // where a Nextcloud takes files in chunks; "" if it is none

	mu     sync.Mutex
	chunks map[string]*chunked
}

type chunked struct {
	destination string
	total       string
	parts       map[int][]byte
}

// NewWebDAV returns a server with an empty folder.
func NewWebDAV() *WebDAV { return newWebDAV("https://dav.example", "/srv/back ups", "") }

// NewNextcloud returns a Nextcloud with an empty folder in the user's files.
func NewNextcloud() *WebDAV {
	return newWebDAV("https://cloud.example", "/sub/remote.php/dav/files/me too/backups", "/sub/remote.php/dav/uploads/me too")
}

func newWebDAV(host, folder, uploads string) *WebDAV {
	d := &WebDAV{
		User: "me too", Password: "abcde-fghij", Address: host + (&url.URL{Path: folder}).EscapedPath(), folder: folder, uploads: uploads,
		files: webdav.Handler{FileSystem: webdav.NewMemFS(), LockSystem: webdav.NewMemLS()}, chunks: map[string]*chunked{},
	}
	d.makeFolders(folder)
	return d
}

func (d *WebDAV) makeFolders(folder string) {
	for i, c := range folder + "/" {
		if c == '/' && i > 0 {
			_ = d.files.FileSystem.Mkdir(context.Background(), folder[:i], 0o700)
		}
	}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// Files returns the files in the folder that are whole.
func (d *WebDAV) Files() map[string][]byte {
	files := map[string][]byte{}
	for name, content := range d.all() {
		if !strings.HasSuffix(name, unfinished) {
			files[name] = content
		}
	}
	return files
}

func (d *WebDAV) all() map[string][]byte {
	files := map[string][]byte{}
	var walk func(folder string)
	walk = func(folder string) {
		f, err := d.files.FileSystem.OpenFile(context.Background(), folder, os.O_RDONLY, 0)
		if err != nil {
			return // it was removed
		}
		infos, err := f.Readdir(-1)
		must(err)
		for _, i := range infos {
			name := path.Join(folder, i.Name())
			if i.IsDir() {
				walk(name)
				continue
			}
			f, err := d.files.FileSystem.OpenFile(context.Background(), name, os.O_RDONLY, 0)
			must(err)
			content, err := io.ReadAll(f)
			must(err)
			files[strings.TrimPrefix(name, d.folder+"/")] = content
		}
	}
	walk(d.folder)
	return files
}

// Put puts a file in the folder.
func (d *WebDAV) Put(name string, content []byte) {
	full := path.Join(d.folder, name)
	d.makeFolders(path.Dir(full))
	must(d.write(full, content))
}

func (d *WebDAV) write(full string, content []byte) error {
	f, err := d.files.FileSystem.OpenFile(context.Background(), full, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	return err
}

// RemoveFolder removes the folder with all in it.
func (d *WebDAV) RemoveFolder() {
	must(d.files.FileSystem.RemoveAll(context.Background(), d.folder))
}

// Uploads returns the names of the files that were begun and aren't whole,
// sorted.
func (d *WebDAV) Uploads() []string {
	var names []string
	for name := range d.all() {
		if whole, ok := strings.CutSuffix(name, unfinished); ok {
			names = append(names, whole)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.chunks {
		names = append(names, strings.TrimPrefix(c.destination, d.folder+"/"))
	}
	slices.Sort(names)
	return names
}

// RoundTrip answers r.
func (d *WebDAV) RoundTrip(r *http.Request) (*http.Response, error) { return roundTrip(d, r) }

func (d *WebDAV) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if d.Before != nil && d.Before(w, r) {
		return
	}
	d.Serve(w, r)
}

// Serve answers r, which Before saw already.
func (d *WebDAV) Serve(w http.ResponseWriter, r *http.Request) {
	if user, password, ok := r.BasicAuth(); !ok || user != d.User || password != d.Password {
		RefuseDAV(w, http.StatusUnauthorized, "Cannot authenticate over ajax calls")
		return
	}
	if d.uploads == "" {
		d.files.ServeHTTP(w, r)
		return
	}
	body, err := io.ReadAll(r.Body) // a Nextcloud keeps nothing of half a file
	if err != nil {
		return
	}
	upload, ok := strings.CutPrefix(r.URL.Path, d.uploads)
	if !ok {
		r.Body = io.NopCloser(bytes.NewReader(body))
		d.files.ServeHTTP(w, r)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	id, name, _ := strings.Cut(strings.Trim(upload, "/"), "/")
	d.toUpload(w, r, id, name, body)
}

// RefuseDAV answers w as a Nextcloud refuses a request.
func RefuseDAV(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?><d:error xmlns:d="DAV:" xmlns:s="http://sabredav.org/ns"><s:exception>Sabre\DAV\Exception</s:exception><s:message>%s</s:message></d:error>`, text(message))
}

// toUpload answers what is asked of the upload id: version 2 of the chunks, as
// Nextcloud's manual has it.
func (d *WebDAV) toUpload(w http.ResponseWriter, r *http.Request, id, name string, body []byte) {
	c := d.chunks[id]
	to, err := url.Parse(r.Header.Get("Destination"))
	switch {
	case r.Method == "PROPFIND" && id == "":
		RefuseDAV(w, http.StatusMethodNotAllowed, "Listing members of this collection is disabled")
	case r.Method == "MKCOL" && c != nil:
		RefuseDAV(w, http.StatusMethodNotAllowed, "The resource you tried to create already exists")
	case r.Method == "MKCOL" && err == nil && strings.HasPrefix(to.Path, d.folder+"/"):
		d.chunks[id] = &chunked{destination: to.Path, parts: map[int][]byte{}}
		w.WriteHeader(http.StatusCreated)
	case c == nil:
		RefuseDAV(w, http.StatusNotFound, "File with name "+id+" could not be located")
	case r.Method == http.MethodDelete && name == "":
		delete(d.chunks, id)
		w.WriteHeader(http.StatusNoContent)
	case err != nil || to.Path != c.destination || r.Header.Get("OC-Total-Length") == "":
		RefuseDAV(w, http.StatusBadRequest, "Missing or other header")
	case r.Method == http.MethodPut:
		number, _ := strconv.Atoi(name)
		if number < 1 || number > 10_000 {
			RefuseDAV(w, http.StatusBadRequest, "Invalid chunk name, must be numeric between 1 and 10000")
			return
		}
		c.parts[number], c.total = body, r.Header.Get("OC-Total-Length")
		w.WriteHeader(http.StatusCreated)
	case r.Method == "MOVE" && name == ".file":
		content, why := c.assemble()
		if why == "" && d.write(c.destination, content) != nil {
			why = "The folder is gone"
		}
		if why != "" {
			RefuseDAV(w, http.StatusBadRequest, why)
			return
		}
		delete(d.chunks, id)
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (c *chunked) assemble() (content []byte, why string) {
	for number := 1; number <= len(c.parts); number++ {
		part, ok := c.parts[number]
		if !ok || number < len(c.parts) && len(part) < minPart {
			return nil, "A chunk is missing or too small"
		}
		content = append(content, part...)
	}
	if strconv.Itoa(len(content)) != c.total {
		return nil, "Chunks on server do not sum up to " + c.total
	}
	return content, ""
}
