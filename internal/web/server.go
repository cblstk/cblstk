package web

import (
	"io/fs"
	"mime"
	"net/http"

	"git.h0stb3rry.org/cblstk/cblstk/web/static"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
	"github.com/a-h/templ"
)

func init() {
	// Go's built-in MIME table lacks .woff2, and /etc/mime.types differs between
	// machines. The only possible error is a malformed extension, so it is dropped.
	_ = mime.AddExtensionType(".woff2", "font/woff2")
}

// NewHandler returns the panel's HTTP handler.
func NewHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /{$}", templ.Handler(templates.Home()))
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(filesOnly{static.FS})))
	return mux
}

// filesOnly hides directories, so the file server returns 404 instead of a listing.
type filesOnly struct {
	fs.FS
}

func (f filesOnly) Open(name string) (fs.File, error) {
	file, err := f.FS.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if info.IsDir() {
		_ = file.Close()
		return nil, fs.ErrNotExist
	}
	return file, nil
}
