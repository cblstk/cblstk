package modrinth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/metadata"
)

func anImage(t *testing.T, path string) Image {
	t.Helper()
	i, err := ParseImage(path)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestPage(t *testing.T) {
	c, _ := newTestClient(t, map[string]string{"/project/gvQqBUqZ": testdata(t, "project.json")})
	got, err := c.Page(t.Context(), lithium)
	if err != nil {
		t.Fatal(err)
	}
	want := Page{
		Project: Project{
			ID: lithium, Title: "Lithium", Side: SideAny, Downloads: 154419528,
			Followers: 24890, Created: time.Date(2021, 1, 3, 0, 53, 34, 936851000, time.UTC), Updated: time.Date(2026, 12, 17, 17, 37, 9, 70983000, time.UTC),
			Description: "No-compromises game logic optimization mod, useful for both single-player games and multi-player servers.",
			Icon:        anImage(t, "/data/gvQqBUqZ/bcc8686c13af0143adf4285d741256af824f70b7_96.webp"),
		},
		Body:    "Lithium is a **modern** optimization mod.",
		License: License{ID: "LGPL-3.0-only", Name: "GNU Lesser General Public License v3.0 only"}, Categories: []Category{"optimization", "library"},
		Source: "https://github.com/caffeinemc/lithium-fabric", Issues: "https://github.com/caffeinemc/lithium-fabric/issues",
		Gallery: []Shot{
			{Preview: anImage(t, "/data/gvQqBUqZ/images/one.png"), Full: anImage(t, "/data/gvQqBUqZ/images/one.png")},
			{Preview: anImage(t, "/data/gvQqBUqZ/images/two_350.webp"), Full: anImage(t, "/data/gvQqBUqZ/images/two.png"), Title: "Two", Description: "The second"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Page =\n%+v, want\n%+v", got, want)
	}
	if _, err := c.Page(t.Context(), fabricAPI); !errors.Is(err, ErrNotFound) {
		t.Errorf("Page of nothing: %v, want ErrNotFound", err)
	}
}

func TestPageOfABrokenAnswer(t *testing.T) {
	c, _ := newTestClient(t, map[string]string{"/project/gvQqBUqZ": `{"id": "../users", "title": "?"}`})
	if got, err := c.Page(t.Context(), lithium); err == nil {
		t.Errorf("Page = %+v, want an error", got)
	}
}

func TestLinksAreForTheWeb(t *testing.T) {
	for give, want := range map[string]string{
		"https://a.example/b?c": "https://a.example/b?c", "http://a.example": "http://a.example", "": "", "/a": "", "a.example": "",
		"ftp://a.example": "", "javascript:alert(1)": "", "https://": "", "https://a:b@a.example": "", "https://a.example/%zz": "",
	} {
		if got := webLink(give); got != want {
			t.Errorf("webLink(%q) = %q, want %q", give, got, want)
		}
	}
}

func TestAuthors(t *testing.T) {
	c, _ := newTestClient(t, map[string]string{"/project/gvQqBUqZ/members": `[
		{"user": {"username": "third"}, "accepted": true, "ordering": 1}, {"user": {"username": "first"}, "accepted": true, "ordering": 0},
		{"user": {"username": "invited"}, "accepted": false, "ordering": 0}, {"user": {"username": "second"}, "accepted": true, "ordering": 0}]`})
	if got, err := c.Authors(t.Context(), lithium); err != nil || !slices.Equal(got, []string{"first", "second", "third"}) {
		t.Errorf("Authors = %q, %v", got, err)
	}
	if _, err := c.Authors(t.Context(), fabricAPI); !errors.Is(err, ErrNotFound) {
		t.Errorf("Authors of nothing: %v, want ErrNotFound", err)
	}
}

func TestHistory(t *testing.T) {
	one := strings.Replace(aVersion("aaaaaaaa", "gvQqBUqZ", "release", 1, ""), "{", `{"changelog": "*Fixes*", `, 1)
	c, s := newTestClient(t, map[string]string{"/project/gvQqBUqZ/version": "[" + one + "," + aVersion("bbbbbbbb", "gvQqBUqZ", "beta", 2, "") + "]"})
	got, err := c.History(t.Context(), lithium, fabric)
	if err != nil || !slices.Equal(ids(got), []ID{"bbbbbbbb", "aaaaaaaa"}) || got[0].Changelog != "" || got[1].Changelog != "*Fixes*" {
		t.Errorf("History = %+v, %v", got, err)
	}
	if !strings.Contains(s.queries[0], "include_changelog=true") {
		t.Errorf("Modrinth was asked %q, want changelogs", s.queries[0])
	}
}

func TestParseImage(t *testing.T) {
	for path, want := range map[string]bool{
		"/data/AANobbMI/images/a.png": true, "/data/a b.webp": true, "/data/é.png": true, "/data/" + strings.Repeat("a", maxImagePath-6): true,
		"/data/" + strings.Repeat("a", maxImagePath-5): false,
		"": false, "/": false, "/data": false, "/data/": false, "data/a.png": false, "/other/a.png": false, "/data/../other/a.png": false,
		"/data/./a.png": false, "/data//a.png": false, "/data/a.png/": false, "//evil.example/data/a.png": false, "/data/a\nb.png": false,
		"/data/a\\b.png": false, "https://cdn.modrinth.com/data/a.png": false,
	} {
		i, err := ParseImage(path)
		if (err == nil) != want || want && i.Path() != path || err != nil && !errors.Is(err, ErrInvalidImage) {
			t.Errorf("ParseImage(%q) = %q, %v; want it accepted: %v", path, i.Path(), err, want)
		}
	}
}

func TestImageAt(t *testing.T) {
	for raw, want := range map[string]string{
		"https://cdn.modrinth.com/data/a%20b.png?width=2": "/data/a b.png", "http://cdn.modrinth.com/data/a.png": "",
		"https://evil.example/data/a.png": "", "https://a:b@cdn.modrinth.com/data/a.png": "", "https://cdn.modrinth.com/data/%2e%2e/a.png": "",
		"https://cdn.modrinth.com:81/data/a.png": "",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if i, ok := ImageAt(u); i.Path() != want || ok != (want != "") {
			t.Errorf("ImageAt(%s) = %q, %v; want %q", raw, i.Path(), ok, want)
		}
	}
}

// images stands in for Modrinth's files.
func images(t *testing.T, files map[string]string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png") // whatever it is
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	c := NewClient()
	c.Files = srv.URL
	return c
}

func TestImage(t *testing.T) {
	const png = "\x89PNG\x0D\x0A\x1A\x0A"
	big := png + strings.Repeat("a", 2000)
	files := map[string]string{
		"/data/a b.png": big, "/data/a.jpg": "\xFF\xD8\xFF", "/data/a.gif": "GIF89a", "/data/a.webp": "RIFF\x00\x00\x00\x00WEBPVP",
		"/data/a.svg": `<svg xmlns="http://www.w3.org/2000/svg"></svg>`, "/data/html.png": "<html><script>alert(1)</script>", "/data/a.jar": "PK\x03\x04",
		"/data/most.png": png + strings.Repeat("a", maxImage-len(png)), "/data/more.png": png + strings.Repeat("a", maxImage-len(png)+1), "/data/none.png": "",
	}
	c := images(t, files)
	for path, want := range map[string]string{
		"/data/a b.png": "image/png", "/data/a.jpg": "image/jpeg", "/data/a.gif": "image/gif", "/data/a.webp": "image/webp", "/data/most.png": "image/png",
	} {
		p, err := c.Image(t.Context(), anImage(t, path))
		if err != nil {
			t.Errorf("Image(%s): %v", path, err)
			continue
		}
		body, err := io.ReadAll(p)
		if err != nil || string(body) != files[path] || p.Type != want || p.Size != int64(len(files[path])) {
			t.Errorf("Image(%s) = %d bytes of %d, %q, %v; want %q", path, len(body), p.Size, p.Type, err, want)
		}
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	}
	for _, path := range []string{"/data/a.svg", "/data/html.png", "/data/a.jar"} {
		if _, err := c.Image(t.Context(), anImage(t, path)); !errors.Is(err, ErrNoImage) {
			t.Errorf("Image(%s): %v, want ErrNoImage", path, err)
		}
	}
	for _, path := range []string{"/data/more.png", "/data/none.png"} {
		if _, err := c.Image(t.Context(), anImage(t, path)); err == nil {
			t.Errorf("Image(%s) worked", path)
		}
	}
	if _, err := c.Image(t.Context(), anImage(t, "/data/missing.png")); !errors.Is(err, ErrNotFound) {
		t.Errorf("Image of nothing: %v, want ErrNotFound", err)
	}
}

// TestImagesAtOnce: only so many are read at a time, and one that is closed,
// or was none, makes room for the next.
func TestImagesAtOnce(t *testing.T) {
	c := images(t, map[string]string{"/data/a.gif": "GIF89a", "/data/a.txt": "text"})
	gif, text := anImage(t, "/data/a.gif"), anImage(t, "/data/a.txt")
	for range imagesAtOnce + 1 {
		if _, err := c.Image(t.Context(), text); !errors.Is(err, ErrNoImage) {
			t.Fatalf("what is none: %v", err)
		}
		if _, err := c.Image(t.Context(), anImage(t, "/data/none")); !errors.Is(err, ErrNotFound) {
			t.Fatalf("what is missing: %v", err)
		}
	}
	var open []Picture
	for range imagesAtOnce {
		p, err := c.Image(t.Context(), gif)
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, p)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Image(ctx, gif); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("one more than there is room for: %v, want it to wait", err)
	}
	_ = open[0].Close()
	p, err := c.Image(t.Context(), gif)
	if err != nil {
		t.Fatalf("after one was closed: %v", err)
	}
	for _, p := range append(open[1:], p) {
		_ = p.Close()
	}
}

func TestPageFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "slow down", http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c := NewClient()
	c.API, c.Files = srv.URL, srv.URL
	for name, call := range map[string]func() error{
		"page":    func() error { _, err := c.Page(t.Context(), lithium); return err },
		"authors": func() error { _, err := c.Authors(t.Context(), lithium); return err },
		"history": func() error { _, err := c.History(t.Context(), lithium, fabric); return err },
		"image":   func() error { _, err := c.Image(t.Context(), anImage(t, "/data/a.png")); return err },
	} {
		if err := call(); !errors.Is(err, metadata.ErrTooMany) {
			t.Errorf("%s: %v, want ErrTooMany", name, err)
		}
	}
}
