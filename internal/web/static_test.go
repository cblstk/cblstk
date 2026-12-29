package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// getStatic asks h for a static file, as a browser that has the version etag of
// it, "" for none.
func getStatic(h http.Handler, path, etag string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestStaticFiles(t *testing.T) {
	files := fstest.MapFS{
		"css/a.css":         {Data: []byte("a {}")},
		"js/worker.js":      {Data: []byte("1")},
		"fonts/F-1.woff2":   {Data: []byte("font")},
		"fonts/LICENSE.txt": {Data: []byte("free")},
	}
	h := newStaticFiles(files)
	tests := []struct {
		name, path string
		wantCode   int
		wantCache  string
	}{
		{name: "a style is checked at each use", path: "/css/a.css", wantCode: http.StatusOK, wantCache: "no-cache"},
		{name: "a font stays for a year", path: "/fonts/F-1.woff2", wantCode: http.StatusOK, wantCache: "public, max-age=31536000, immutable"},
		{name: "its license does not", path: "/fonts/LICENSE.txt", wantCode: http.StatusOK, wantCache: "no-cache"},
		{name: "a folder", path: "/css/", wantCode: http.StatusNotFound},
		{name: "a folder without its slash", path: "/css", wantCode: http.StatusNotFound},
		{name: "a missing font", path: "/fonts/F-2.woff2", wantCode: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := getStatic(h, tt.path, "")
			if rec.Code != tt.wantCode || rec.Header().Get("Cache-Control") != tt.wantCache {
				t.Errorf("status %d, Cache-Control %q; want %d, %q", rec.Code, rec.Header().Get("Cache-Control"), tt.wantCode, tt.wantCache)
			}
			if got := rec.Header().Get("ETag") != ""; got != (tt.wantCode == http.StatusOK) {
				t.Errorf("ETag %q for status %d", rec.Header().Get("ETag"), rec.Code)
			}
		})
	}
}

// TestStaticFiles_Unchanged checks that a browser gets a file again only once
// its content has changed, as after an update of cblstk.
func TestStaticFiles_Unchanged(t *testing.T) {
	before := newStaticFiles(fstest.MapFS{"a.css": {Data: []byte("a {}")}})
	after := newStaticFiles(fstest.MapFS{"a.css": {Data: []byte("b {}")}})
	etag := getStatic(before, "/a.css", "").Header().Get("ETag")
	if rec := getStatic(before, "/a.css", etag); rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Errorf("the same file: status %d with %d bytes, want an empty 304", rec.Code, rec.Body.Len())
	}
	if rec := getStatic(after, "/a.css", etag); rec.Code != http.StatusOK || rec.Body.String() != "b {}" {
		t.Errorf("after a change: status %d, body %q; want the new content", rec.Code, rec.Body)
	}
}

// TestStaticFiles_Served checks that the panel serves its own files so, the
// service worker at its address of its own included.
func TestStaticFiles_Served(t *testing.T) {
	for _, path := range []string{"/static/css/cblstk.css", "/static/js/console.js", "/static/logo.svg", "/worker.js"} {
		rec, _ := serve(demoPanel(), http.MethodGet, path, false)
		if rec.Code != http.StatusOK || rec.Header().Get("ETag") == "" || rec.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("GET %s: status %d, headers %v; want an ETag and no-cache", path, rec.Code, rec.Header())
		}
	}
	css, _ := serve(demoPanel(), http.MethodGet, "/static/css/cblstk.css", false)
	fonts := 0
	for part := range strings.SplitSeq(css.Body.String(), `url("`) {
		path, _, ok := strings.Cut(part, `")`)
		if !ok || !strings.HasPrefix(path, "/static/fonts/") {
			continue
		}
		fonts++
		rec, _ := serve(demoPanel(), http.MethodGet, path, false)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
			t.Errorf("the stylesheet's font %s: status %d, Cache-Control %q", path, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
	if fonts == 0 {
		t.Error("the stylesheet loads no fonts")
	}
}
