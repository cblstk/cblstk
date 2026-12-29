package web

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
)

// The Cache-Control of the static files. A font's name changes with its content
// (a test in web/static checks that), so a browser keeps it for a year. It asks at
// each use if another file has changed, so that an update of cblstk shows at once.
const (
	cacheFont  = "public, max-age=31536000, immutable"
	cacheOther = "no-cache"
)

// staticFiles serves the files of files by their path, and nothing for its
// folders. etags has every file's version, from its content.
type staticFiles struct {
	files fs.FS
	etags map[string]string
}

// newStaticFiles reads every file in files once. Those are embedded, so it can
// only fail where the binary itself is broken: such a file is not served.
func newStaticFiles(files fs.FS) staticFiles {
	s := staticFiles{files: files, etags: map[string]string{}}
	_ = fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		s.etags[name] = fmt.Sprintf("%q", hex.EncodeToString(sum[:16]))
		return nil
	})
	return s
}

func (s staticFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.serve(w, r, strings.TrimPrefix(r.URL.Path, "/"))
}

// serve answers r with the file name, or 304 if the browser has it as it is.
func (s staticFiles) serve(w http.ResponseWriter, r *http.Request, name string) {
	etag, ok := s.etags[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	cache := cacheOther
	if strings.HasSuffix(name, ".woff2") {
		cache = cacheFont
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", cache)
	http.ServeFileFS(w, r, s.files, name)
}
