package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/static"
)

// The fake panel's files: every call is recorded in f.tasks and answers
// f.fileErr, or as the test has set.

func (f *fakePanel) fileTask(ctx context.Context, by panel.Actor, id int64, format string, args ...any) error {
	if id == panel.NoServer && !by.Admin {
		return panel.ErrForbidden
	}
	if id != panel.NoServer {
		if _, err := f.Server(ctx, by, id); err != nil {
			return err
		}
	}
	f.tasks = append(f.tasks, fmt.Sprintf(format, args...))
	return f.fileErr
}

func (f *fakePanel) Files(ctx context.Context, by panel.Actor, id int64, dir nodeapi.FilePath) (nodeapi.FileList, error) {
	if _, err := f.Server(ctx, by, id); err != nil {
		return nodeapi.FileList{}, err
	}
	f.listed = append(f.listed, dir.String())
	return f.files, f.filesErr
}

func (f *fakePanel) Download(ctx context.Context, by panel.Actor, id int64, p nodeapi.FilePath, open nodeapi.FileSink) error {
	if err := f.fileTask(ctx, by, id, "download %s", p); err != nil {
		return err
	}
	w, err := open(int64(len(f.content)))
	if err != nil {
		return err
	}
	if _, err := io.WriteString(w, f.content[:len(f.content)-f.cut]); err != nil {
		return err
	}
	if f.cut > 0 {
		return errors.New("the disk broke")
	}
	return nil
}

func (f *fakePanel) OpenText(ctx context.Context, by panel.Actor, id int64, p nodeapi.FilePath) (panel.Text, error) {
	return f.text, f.fileTask(ctx, by, id, "open %s", p)
}

func (f *fakePanel) SaveText(ctx context.Context, by panel.Actor, id int64, p nodeapi.FilePath, t panel.Text) error {
	return f.fileTask(ctx, by, id, "save %s %q %s %t", p, t.Content, t.Sum, t.CRLF)
}

func (f *fakePanel) Upload(ctx context.Context, by panel.Actor, id int64, p nodeapi.FilePath, replace bool, content io.Reader) error {
	if f.failOn == p.Name() {
		_ = f.fileTask(ctx, by, id, "refuse %s", p)
		return nodeapi.ErrFileExists
	}
	data, err := io.ReadAll(content)
	return errors.Join(err, f.fileTask(ctx, by, id, "upload %s %q %t", p, data, replace))
}

func (f *fakePanel) MakeDir(ctx context.Context, by panel.Actor, id int64, p nodeapi.FilePath) error {
	return f.fileTask(ctx, by, id, "mkdir %s", p)
}

func (f *fakePanel) MoveFile(ctx context.Context, by panel.Actor, id int64, from, to nodeapi.FilePath) error {
	return f.fileTask(ctx, by, id, "move %s %s", from, to)
}

func (f *fakePanel) RemoveFile(ctx context.Context, by panel.Actor, id int64, p nodeapi.FilePath) error {
	return f.fileTask(ctx, by, id, "remove %s", p)
}

func (f *fakePanel) CleanUp(ctx context.Context, by panel.Actor, id int64) error {
	return f.fileTask(ctx, by, id, "clean up")
}

// uploadForm is an upload form as a browser sends it: replace first, then
// each file (name, content).
func uploadForm(t *testing.T, replace bool, files ...[2]string) (contentType string, body *bytes.Buffer) {
	t.Helper()
	body = &bytes.Buffer{}
	w := multipart.NewWriter(body)
	if replace {
		if err := w.WriteField("replace", "yes"); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		part, err := w.CreateFormFile("file", f[0])
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(part, f[1])
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return w.FormDataContentType(), body
}

// postUpload posts an upload form as the owner bob.
func postUpload(p *fakePanel, token, path, contentType string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, body)
	req.Host = "localhost:8080"
	req.Header.Set("Content-Type", contentType)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	rec := httptest.NewRecorder()
	panelHandler(p)(slog.New(slog.DiscardHandler)).ServeHTTP(rec, req)
	return rec
}

func TestFilesPage(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	at := time.Date(2026, 12, 23, 10, 30, 0, 0, time.UTC)
	p.files = nodeapi.FileList{More: true, Entries: []nodeapi.FileEntry{
		{Name: "sub dir", Kind: nodeapi.KindFolder, ModTime: at},
		{Name: "a&b.toml", Kind: nodeapi.KindFile, Size: 2048, ModTime: at},
		{Name: "mod.jar", Kind: nodeapi.KindFile, Size: 5, ModTime: at},
		{Name: "huge.log", Kind: nodeapi.KindFile, Size: panel.MaxTextBytes + 1, ModTime: at},
		{Name: "link", Kind: nodeapi.KindOther, ModTime: at},
		{Name: "bad\ufffdname", Kind: nodeapi.KindOther, ModTime: at},
	}}

	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/files?path=config%2Fx", false)

	body := rec.Body.String()
	if rec.Code != http.StatusOK || !slices.Equal(p.listed, []string{"config/x"}) {
		t.Fatalf("status %d, listed %q", rec.Code, p.listed)
	}
	wantBody(t, body,
		`<a href="/servers/1/files">Files</a>`, `<a href="/servers/1/files?path=config" data-press="h">config</a>`, `<a href="/servers/1/files?path=config%2Fx">x</a>`,
		`<a href="/servers/1/files?path=config%2Fx%2Fsub+dir" data-open>sub dir/</a>`,
		`<a href="/servers/1/files/edit?path=config%2Fx%2Fa%26b.toml" data-open data-testid="file-edit">a&amp;b.toml</a>`, "2.0 KiB", "2026-12-23 10:30 UTC",
		`href="/servers/1/files/download?path=config%2Fx%2Fmod.jar"`, `href="/servers/1/files/item?path=config%2Fx%2Flink"`,
		`action="/servers/1/files/upload?path=config%2Fx"`, `name="path" value="config/x"`, "Only the first 6 are shown.",
	)
	for what, want := range map[string]int{"file-row": 6, "file-edit": 1, "file-download": 3, "file-item": 5, "files-running": 0, "clean-up": 0} {
		if got := strings.Count(body, `data-testid="`+what+`"`); got != want {
			t.Errorf("%d %s, want %d", got, what, want)
		}
	}
}

func TestFilesPageOfTheServer(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/files", false)
	wantBody(t, rec.Body.String(), "No files yet")
	if strings.Contains(rec.Body.String(), `data-testid="clean-up"`) {
		t.Error("clean-up is offered with nothing left over")
	}

	p.servers[0].Jar, p.servers[0].State = "fabric-server-26.3-7.jar", nodeapi.StateRunning
	p.files.Entries = []nodeapi.FileEntry{
		{Name: "libraries", Kind: nodeapi.KindFolder}, {Name: "fabric-server-26.2-6.jar", Kind: nodeapi.KindFile},
	}
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/files", false)
	body := rec.Body.String()
	wantBody(t, body, `data-testid="files-running"`, `action="/servers/1/files/cleanup"`)
	if got := strings.Count(body, `data-testid="leftover"`); got != 2 {
		t.Errorf("%d leftovers, want 2", got)
	}

	p.files.Entries = p.files.Entries[1:]
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/files", false)
	wantBody(t, rec.Body.String(), `data-testid="leftover">fabric-server-26.2-6.jar</li>`)
}

// TestAddIsInSight: a folder can have hundreds of files, and what adds to it is below
// them, so a link above leads there.
func TestAddIsInSight(t *testing.T) {
	doc := open(t, wholePanel(), "/servers/1/files")
	links := byTestID(doc, "files-add")
	if len(links) != 1 {
		t.Fatalf("%d links to what adds files, want 1", len(links))
	}
	to := strings.TrimPrefix(attr(links[0], "href"), "#")
	place := find(doc, func(n *html.Node) bool { return to != "" && attr(n, "id") == to })
	if len(place) != 1 || len(byTestID(place[0], "upload")) != 1 || len(byTestID(place[0], "new-folder")) != 1 {
		t.Errorf("it leads to #%s, which is there %d times, want once with both forms", to, len(place))
	}
}

func TestFileSizes(t *testing.T) {
	tests := []struct {
		size     int64
		want     string
		wantEdit bool
	}{
		{size: 0, want: "0 B", wantEdit: true},
		{size: 1023, want: "1023 B", wantEdit: true},
		{size: 1024, want: "1.0 KiB", wantEdit: true},
		{size: 1<<20 - 1, want: "1024.0 KiB", wantEdit: true},
		{size: panel.MaxTextBytes, want: "1.0 MiB", wantEdit: true},
		{size: panel.MaxTextBytes + 1, want: "1.0 MiB", wantEdit: false},
		{size: 3 << 30, want: "3.0 GiB", wantEdit: false},
	}
	for _, tt := range tests {
		p := fabricPanel(panel.RoleOwner)
		p.files.Entries = []nodeapi.FileEntry{{Name: "a.txt", Kind: nodeapi.KindFile, Size: tt.size}}
		rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/files", false)
		body := rec.Body.String()
		if edit := strings.Contains(body, `data-testid="file-edit"`); !strings.Contains(body, ">"+tt.want+"<") || edit != tt.wantEdit {
			t.Errorf("%d bytes: not shown as %q, or edit offered = %t, want %t", tt.size, tt.want, edit, tt.wantEdit)
		}
	}
}

// fileRoutes is every page and form about a server's files.
var fileRoutes = []struct {
	method, path string
	form         url.Values
}{
	{method: http.MethodGet, path: "/servers/1/files"},
	{method: http.MethodGet, path: "/servers/1/files/download?path=a"},
	{method: http.MethodGet, path: "/servers/1/files/edit?path=a"},
	{method: http.MethodGet, path: "/servers/1/files/item?path=a"},
	{method: http.MethodPost, path: "/servers/1/files/edit", form: url.Values{"path": {"a"}}},
	{method: http.MethodPost, path: "/servers/1/files/upload"},
	{method: http.MethodPost, path: "/servers/1/files/folder", form: url.Values{"name": {"a"}}},
	{method: http.MethodPost, path: "/servers/1/files/move", form: url.Values{"path": {"a"}, "to": {"b"}}},
	{method: http.MethodPost, path: "/servers/1/files/remove", form: url.Values{"path": {"a"}}},
	{method: http.MethodPost, path: "/servers/1/files/cleanup", form: url.Values{}},
	{method: http.MethodGet, path: "/servers/1/properties"},
	{method: http.MethodPost, path: "/servers/1/properties", form: url.Values{}},
	{method: http.MethodGet, path: "/servers/1/content"},
	{method: http.MethodGet, path: "/servers/1/content?kind=resourcepack"},
	{method: http.MethodGet, path: "/servers/1/content?q=a"},
	{method: http.MethodGet, path: "/servers/1/content/results"},
	{method: http.MethodGet, path: "/servers/1/content/offer?kind=mod&project=aaaaaaaa"},
	{method: http.MethodPost, path: "/servers/1/content/install", form: url.Values{"kind": {"mod"}, "project": {"aaaaaaaa"}, "version": {"aversio1"}}},
	{method: http.MethodPost, path: "/servers/1/content/install", form: url.Values{"kind": {"resourcepack"}, "project": {"aaaaaaaa"}, "version": {"aversio1"}}},
	{method: http.MethodPost, path: "/servers/1/content/update", form: url.Values{"kind": {"mod"}, "file": {"a.jar"}}},
	{method: http.MethodGet, path: "/servers/1/content/updates"},
	{method: http.MethodPost, path: "/servers/1/content/updates", form: url.Values{"kind": {"mod"}}},
	{method: http.MethodPost, path: "/servers/1/content/switch", form: url.Values{"kind": {"mod"}, "file": {"a.jar"}, "to": {"off"}}},
	{method: http.MethodPost, path: "/servers/1/content/remove", form: url.Values{"kind": {"mod"}, "file": {"a.jar"}}},
	{method: http.MethodPost, path: "/servers/1/content/remove", form: url.Values{"kind": {"resourcepack"}}},
	{method: http.MethodGet, path: "/servers/1/upgrades/check?version=26.4"},
	{method: http.MethodGet, path: "/servers/1/modpack"},
	{method: http.MethodPost, path: "/servers/1/modpack", form: url.Values{"version": {"newpack1"}}},
}

func TestFileRoutes_ByRole(t *testing.T) {
	for _, tt := range fileRoutes {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			for role, want := range map[panel.Role]int{panel.RoleOperator: http.StatusForbidden, panel.RoleViewer: http.StatusForbidden} {
				p := fabricPanel(role)
				p.servers[0].Pack = "oldpack1"
				rec, _ := request(panelHandler(p), tt.method, tt.path, bobToken, tt.form, nil)
				if rec.Code != want || len(p.tasks)+len(p.listed) != 0 {
					t.Errorf("%s: status %d, asked %q; want %d and nothing", role, rec.Code, p.tasks, want)
				}
			}
			p := fabricPanel("")
			p.gone.Store(true)
			if rec, _ := request(panelHandler(p), tt.method, tt.path, bobToken, tt.form, nil); rec.Code != http.StatusNotFound || rec.Body.String() != "404 page not found\n" {
				t.Errorf("no role: status %d, body %q; want a bare 404", rec.Code, rec.Body)
			}
			// The role can go between the page's look and the panel's.
			p = fabricPanel(panel.RoleOwner)
			p.servers[0].Pack = "oldpack1"
			p.fileErr, p.filesErr = panel.ErrForbidden, panel.ErrForbidden
			if rec, _ := request(panelHandler(p), tt.method, tt.path, bobToken, tt.form, nil); rec.Code != http.StatusForbidden && !strings.Contains(tt.path, "item") && !strings.Contains(tt.path, "upload") {
				t.Errorf("refused by the panel: status %d, want 403", rec.Code)
			}
		})
	}

}

func TestFileRoutesRefuseABadPath(t *testing.T) {
	bad := url.Values{"path": {"../x"}}
	for _, tt := range fileRoutes {
		if !strings.Contains(tt.path, "/files") || strings.HasSuffix(tt.path, "cleanup") {
			continue // takes no path
		}
		target, form := tt.path, tt.form
		if form == nil {
			target, _, _ = strings.Cut(target, "?")
			target += "?" + bad.Encode()
		} else {
			form = bad
		}
		p := fabricPanel(panel.RoleOwner)
		rec, _ := request(panelHandler(p), tt.method, target, bobToken, form, nil)
		if rec.Code != http.StatusNotFound || len(p.tasks)+len(p.listed) != 0 {
			t.Errorf("%s %s: status %d, asked %q; want 404 and nothing", tt.method, target, rec.Code, p.tasks)
		}
	}
	p := fabricPanel(panel.RoleOwner)
	if rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/files/item", false); rec.Code != http.StatusNotFound {
		t.Errorf("the server's own folder as an item: status %d, want 404", rec.Code)
	}
}

func TestDownloadAFile(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	p.content = "<script>alert(1)</script>"

	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/files/download?path=web%2Fs%C3%BC+%22x%22.html", false)

	if rec.Code != http.StatusOK || rec.Body.String() != p.content {
		t.Fatalf("status %d, body %q", rec.Code, rec.Body)
	}
	for name, want := range map[string]string{
		"Content-Type": "application/octet-stream", "Content-Length": "25", "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff",
		"Content-Disposition": `attachment; filename*=utf-8''s%C3%BC%20%22x%22.html`,
	} {
		if got := rec.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestADownloadThatFails(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	p.fileErr = nodeapi.ErrNoFile
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/files/download?path=logs%2Fa.log", false)
	if rec.Code != http.StatusNotFound || rec.Header().Get("Content-Disposition") != "" {
		t.Errorf("status %d, headers %v; want a 404 page", rec.Code, rec.Header())
	}
	wantBody(t, rec.Body.String(), `data-testid="files-error"`, "Could not download logs/a.log: no such file or folder.")
	if !slices.Equal(p.listed, []string{"logs"}) {
		t.Errorf("listed %q, want the file's folder", p.listed)
	}

	p = fabricPanel(panel.RoleOwner)
	p.content, p.cut = "0123456789", 5
	rec, logs := serveAs(bobToken, p, http.MethodGet, "/servers/1/files/download?path=a", false)
	if rec.Body.String() != "01234" || !strings.Contains(logs, "the disk broke") {
		t.Errorf("cut short: body %q, logs %q; want what came, and nothing after it", rec.Body, logs)
	}
}

func TestEditAFile(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	p.text = panel.Text{Content: "\n</textarea><b>\n", Sum: "abc", CRLF: true}

	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/files/edit?path=config%2Fa.toml", false)

	wantBody(t, rec.Body.String(), `<a href="/servers/1/files?path=config" data-press="h">config</a>`, `<script src="/static/vendor/ace/ace.js" defer></script>`, `<script src="/static/js/editor.js" defer></script>`)
	if strings.Contains(rec.Body.String(), "data-unsaved") {
		t.Error("a file that was only opened is called unsaved")
	}
	// A browser drops the first line end in a textarea: the file's own
	// comes after one more.
	wantBody(t, rec.Body.String(), ">\n\n&lt;/textarea&gt;&lt;b&gt;\n</textarea>", `name="path" value="config/a.toml"`, `name="sum" value="abc"`, `name="crlf" value="1"`)

	form := url.Values{"path": {"config/a.toml"}, "sum": {"abc"}, "crlf": {"1"}, "content": {"x\r\n"}}
	rec, _ = request(panelHandler(p), http.MethodPost, "/servers/1/files/edit", bobToken, form, nil)
	if rec.Code != http.StatusOK {
		t.Errorf("save: status %d", rec.Code)
	}
	wantBody(t, rec.Body.String(), `data-testid="files-notice">Saved config/a.toml.</p>`)
	if want := []string{"open config/a.toml", `save config/a.toml "x\r\n" abc true`}; !slices.Equal(p.tasks, want) {
		t.Errorf("asked %q, want %q", p.tasks, want)
	}
}

// TestEditorModes: a file is coloured as what it is, going by its name. Ace has a file for
// each, which has to be there.
func TestEditorModes(t *testing.T) {
	for name, want := range map[string]string{
		"config/a.json": "json", "pack.mcmeta": "json", "B.JSON": "json", "a.yml": "yaml", "a.yaml": "yaml",
		"a.toml": "toml", "server.properties": "properties", "eula.txt": "", "json": "", "a.json.bak": "",
	} {
		p := fabricPanel(panel.RoleOwner)
		p.text = panel.Text{Content: "x", Sum: "abc"}
		rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/files/edit?path="+url.QueryEscape(name), false)
		form := byTestID(parse(t, rec.Body), "file-editor")
		if len(form) != 1 || attr(form[0], "data-mode") != want {
			t.Errorf("%s: %d editors, or not for %q", name, len(form), want)
		}
		if want != "" {
			if _, err := static.FS.ReadFile("vendor/ace/mode-" + want + ".js"); err != nil {
				t.Error(err)
			}
		}
	}
}

// TestSaveAndStay: with stay, as the editor's :w sends it, the answer is the editor with the
// file as it is now, so that it can be saved again. What fails is answered as without it.
func TestSaveAndStay(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	p.text = panel.Text{Content: "x\n", Sum: "new"}
	form := url.Values{"path": {"config/a.toml"}, "sum": {"abc"}, "content": {"x\r\n"}, "stay": {"1"}}
	rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/files/edit", bobToken, form, nil)
	if want := []string{`save config/a.toml "x\r\n" abc false`, "open config/a.toml"}; rec.Code != http.StatusOK || !slices.Equal(p.tasks, want) {
		t.Errorf("status %d, asked %q, want %q", rec.Code, p.tasks, want)
	}
	wantBody(t, rec.Body.String(), `data-testid="file-editor"`, `name="sum" value="new"`, "x\n</textarea>")
	if strings.Contains(rec.Body.String(), "data-unsaved") {
		t.Error("what was saved is called unsaved")
	}

	p.fileErr = nodeapi.ErrFileChanged
	rec, _ = request(panelHandler(p), http.MethodPost, "/servers/1/files/edit", bobToken, form, nil)
	if rec.Code != http.StatusConflict {
		t.Errorf("a file that has changed: status %d, want 409", rec.Code)
	}
	wantBody(t, rec.Body.String(), "data-unsaved", `name="sum" value="abc"`)
}

// TestVimButton: it is off at first, and hidden until Ace is there, which has the keys.
func TestVimButton(t *testing.T) {
	rec, _ := serveAs(bobToken, fabricPanel(panel.RoleOwner), http.MethodGet, "/servers/1/files/edit?path=config%2Fa.toml", false)
	doc := parse(t, rec.Body)
	button := byTestID(doc, "vim-button")
	if len(button) != 1 || attr(button[0], "type") != "button" || !hasAttr(button[0], "data-vim-button") || !hasAttr(button[0].Parent, "hidden") {
		t.Fatalf("%d buttons for vim's keys, want a hidden one that sends no form", len(button))
	}
	if words := spoken(button[0]); !strings.Contains(words, "Vim: on") || !strings.Contains(words, "Vim: off") {
		t.Errorf("it says %q, want both words, of which the stylesheet shows one", words)
	}
	if got := attr(byTestID(doc, "file-editor")[0], "data-folder"); got != "/servers/1/files?path=config" {
		t.Errorf(":q leads to %q", got)
	}
}

func TestASaveThatFailsKeepsTheText(t *testing.T) {
	form := url.Values{"path": {"a.toml"}, "sum": {"abc"}, "content": {"my text"}}
	tests := []struct {
		name     string
		err      error
		wantCode int
		want     []string
		again    bool
	}{
		{name: "changed", err: nodeapi.ErrFileChanged, wantCode: http.StatusConflict, want: []string{"the file has changed since it was opened"}, again: true},
		{name: "busy", err: nodeapi.ErrBusy, wantCode: http.StatusConflict, want: []string{"try again in a minute"}},
		{name: "a failure", err: errors.New("open /secret/path"), wantCode: http.StatusInternalServerError, want: []string{"internal error"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel(panel.RoleOwner)
			p.fileErr = tt.err
			rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/files/edit", bobToken, form, nil)
			body := rec.Body.String()
			if rec.Code != tt.wantCode {
				t.Errorf("status %d, want %d", rec.Code, tt.wantCode)
			}
			wantBody(t, body, append(tt.want, "data-unsaved", "my text</textarea>", `name="sum" value="abc"`)...)
			if got := strings.Contains(body, "Open it as it is now"); got != tt.again {
				t.Errorf("a link to the file as it is: %t, want %t", got, tt.again)
			}
			if strings.Contains(body, "/secret/path") {
				t.Error("the page names a path of the machine")
			}
		})
	}
}

// TestTheEditorTakesItsLargestFile: 1 MiB of line ends is 6 MiB of form.
func TestTheEditorTakesItsLargestFile(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	form := url.Values{"path": {"a"}, "sum": {"abc"}, "content": {strings.Repeat("\r\n", panel.MaxTextBytes)}}
	if rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/files/edit", bobToken, form, nil); rec.Code != http.StatusOK {
		t.Errorf("status %d, want 200", rec.Code)
	}
	form.Set("content", strings.Repeat("\r\n", 2*panel.MaxTextBytes))
	if rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/files/edit", bobToken, form, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("twice that: status %d, want 400", rec.Code)
	}
}

func TestEditRefusesWhatIsNoText(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	p.fileErr = panel.ErrNotText
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/files/edit?path=mods%2Fa.bin", false)
	if rec.Code != http.StatusConflict {
		t.Errorf("status %d, want 409", rec.Code)
	}
	wantBody(t, rec.Body.String(), "Could not edit mods/a.bin: not a text file.")
}

func TestFileChanges(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		form       url.Values
		err        error
		wantCode   int
		wantTask   string // "" for none
		wantListed string
		wantBody   string
	}{
		{name: "a folder", path: "folder", form: url.Values{"path": {"mods"}, "name": {"new"}}, wantCode: 200, wantTask: "mkdir mods/new", wantListed: "mods", wantBody: "Made the folder new."},
		{name: "a folder with a path for a name", path: "folder", form: url.Values{"name": {"a/b"}}, wantCode: 409, wantBody: "not a file name cblstk allows"},
		{name: "a folder that is there", path: "folder", form: url.Values{"name": {"a"}}, err: nodeapi.ErrFileExists, wantCode: 409, wantTask: "mkdir a", wantBody: "Could not make the folder: there is a file or folder of that name already."},
		{name: "a move", path: "move", form: url.Values{"path": {"a.jar"}, "to": {"/mods/b.jar"}}, wantCode: 200, wantTask: "move a.jar mods/b.jar", wantListed: "mods", wantBody: "Renamed a.jar to mods/b.jar."},
		{name: "a move out", path: "move", form: url.Values{"path": {"mods/a.jar"}, "to": {"../b.jar"}}, wantCode: 409, wantListed: "mods", wantBody: "not a file name cblstk allows"},
		{name: "a removal", path: "remove", form: url.Values{"path": {"mods/a.jar"}}, wantCode: 200, wantTask: "remove mods/a.jar", wantListed: "mods", wantBody: "Deleted mods/a.jar."},
		{name: "a removal while it runs", path: "remove", form: url.Values{"path": {"a"}}, err: nodeapi.ErrRunning, wantCode: 409, wantTask: "remove a", wantBody: "stop it first"},
		{name: "a clean-up", path: "cleanup", form: url.Values{}, wantCode: 200, wantTask: "clean up", wantBody: "Deleted what upgrades had left."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel(panel.RoleOwner)
			p.fileErr = tt.err
			rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/files/"+tt.path, bobToken, tt.form, nil)
			if rec.Code != tt.wantCode || strings.Join(p.tasks, ",") != tt.wantTask || !slices.Equal(p.listed, []string{tt.wantListed}) {
				t.Errorf("status %d, asked %q, listed %q; want %d, %q, %q", rec.Code, p.tasks, p.listed, tt.wantCode, tt.wantTask, tt.wantListed)
			}
			wantBody(t, rec.Body.String(), tt.wantBody)
		})
	}
}

func TestFileItemPage(t *testing.T) {
	rec, _ := serveAs(bobToken, fabricPanel(panel.RoleOwner), http.MethodGet, "/servers/1/files/item?path=mods%2Fa.jar", false)
	wantBody(t, rec.Body.String(), `<a href="/servers/1/files?path=mods" data-press="h">mods</a>`, `name="to" value="mods/a.jar"`,
		`action="/servers/1/files/move"`, `action="/servers/1/files/remove"`)
}

func TestAListThatFails(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	p.filesErr = errors.New("dial /run/secret")
	rec, logs := serveAs(bobToken, p, http.MethodGet, "/servers/1/files", false)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(logs, "/run/secret") || strings.Contains(rec.Body.String(), "/run/secret") {
		t.Errorf("status %d, logs %q", rec.Code, logs)
	}
	wantBody(t, rec.Body.String(), "Could not list the folder: internal error.")
	if strings.Contains(rec.Body.String(), "No files yet") {
		t.Error("the page says there are no files")
	}
}

func TestUpload(t *testing.T) {
	two := [][2]string{{"a.jar", "aa"}, {"b.jar", "b"}}
	tests := []struct {
		name     string
		replace  bool
		files    [][2]string
		failOn   string
		wantCode int
		want     []string
		wantBody []string
	}{
		{name: "two files", files: two, wantCode: 200, want: []string{`upload mods/a.jar "aa" false`, `upload mods/b.jar "b" false`}, wantBody: []string{"Uploaded a.jar, b.jar."}},
		{name: "over others", replace: true, files: two[:1], wantCode: 200, want: []string{`upload mods/a.jar "aa" true`}},
		{name: "a browser that sends its path", files: [][2]string{{"../../x/c.jar", "c"}}, wantCode: 200, want: []string{`upload mods/c.jar "c" false`}},
		{name: "none chosen", files: [][2]string{{"", ""}}, wantCode: 400, wantBody: []string{"Choose a file first."}},
		{
			name: "the second is there already", files: append(two, [2]string{"c.jar", "c"}), failOn: "b.jar", wantCode: 409,
			want:     []string{`upload mods/a.jar "aa" false`, "refuse mods/b.jar"},
			wantBody: []string{"Uploaded a.jar.", "Could not upload b.jar: there is a file or folder of that name already."},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel(panel.RoleOwner)
			p.failOn = tt.failOn
			contentType, body := uploadForm(t, tt.replace, tt.files...)

			rec := postUpload(p, bobToken, "/servers/1/files/upload?path=mods", contentType, body)

			if rec.Code != tt.wantCode || !slices.Equal(p.tasks, tt.want) || !slices.Equal(p.listed, []string{"mods"}) {
				t.Errorf("status %d, asked %q, listed %q; want %d, %q", rec.Code, p.tasks, p.listed, tt.wantCode, tt.want)
			}
			wantBody(t, rec.Body.String(), tt.wantBody...)
			if len(tt.want) == 0 && strings.Contains(rec.Body.String(), "Uploaded") {
				t.Error("the page says something was uploaded")
			}
			if body.Len() != 0 {
				t.Errorf("%d bytes were not read: the browser would show a broken connection", body.Len())
			}
		})
	}
}

func TestABrokenUpload(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	if rec := postUpload(p, bobToken, "/servers/1/files/upload", "text/plain", strings.NewReader("x")); rec.Code != http.StatusBadRequest {
		t.Errorf("no form: status %d, want 400", rec.Code)
	}
	contentType, body := uploadForm(t, false, [2]string{"a", "content"})
	body.Truncate(body.Len() - 10)
	rec := postUpload(p, bobToken, "/servers/1/files/upload", contentType, body)
	if rec.Code < 400 {
		t.Errorf("cut short: status %d, want an error", rec.Code)
	}
	rec = postUpload(p, bobToken, "/servers/1/files/upload", contentType, strings.NewReader("--"))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("nothing in it: status %d, want 400", rec.Code)
	}
	wantBody(t, rec.Body.String(), "The upload was cut short.")
}

// TestTransfersOverAConnection has a real connection, which takes the
// deadlines, serve more requests after a download and an upload.
func TestTransfersOverAConnection(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	p.content = strings.Repeat("0123456789", 100_000)
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := strings.Cut(srv.Listener.Addr().String(), ":")
	srv.Config.Handler = NewHandler(Site{Port: port}, p, &fakeAccounts{}, slog.New(slog.DiscardHandler))
	srv.Start()
	defer srv.Close()
	do := func(method, path, contentType string, body io.Reader) string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", contentType)
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: bobToken})
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer func() { _ = res.Body.Close() }()
		got, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != http.StatusOK {
			t.Errorf("%s %s: status %d, %v", method, path, res.StatusCode, err)
		}
		return string(got)
	}
	for range 2 {
		if got := do(http.MethodGet, "/servers/1/files/download?path=a", "", nil); got != p.content {
			t.Errorf("downloaded %d bytes, want %d", len(got), len(p.content))
		}
		contentType, body := uploadForm(t, false, [2]string{"big", p.content})
		do(http.MethodPost, "/servers/1/files/upload", contentType, body)
	}
}

// deadlines is a response on a connection that records its deadlines.
type deadlines struct {
	http.ResponseWriter
	read, write time.Time
}

func (d *deadlines) SetReadDeadline(t time.Time) error  { d.read = t; return nil }
func (d *deadlines) SetWriteDeadline(t time.Time) error { d.write = t; return nil }

func TestATransferEndsWhenTheBrowserIsIdle(t *testing.T) {
	d := &deadlines{ResponseWriter: httptest.NewRecorder()}
	conn := http.NewResponseController(d)
	soon := func(at time.Time) bool {
		left := time.Until(at)
		return left > 50*time.Second && left <= time.Minute
	}
	body := idleBody{ReadCloser: io.NopCloser(strings.NewReader("ab")), conn: conn}
	if n, err := body.Read(make([]byte, 1)); n != 1 || err != nil || !soon(d.read) {
		t.Errorf("a read: %d, %v, deadline %v; want one in a minute", n, err, d.read)
	}
	if _, err := io.ReadAll(body); err != nil || !d.read.IsZero() {
		t.Errorf("after the end: %v, deadline %v; want none", err, d.read)
	}
	if n, err := (idleWriter{w: d, conn: conn}).Write([]byte("x")); n != 1 || err != nil || !soon(d.write) {
		t.Errorf("a write: %d, %v, deadline %v; want one in a minute", n, err, d.write)
	}

	p := fabricPanel(panel.RoleOwner)
	p.content = "x"
	req := httptest.NewRequest(http.MethodGet, "/servers/1/files/download?path=a", nil)
	req.Host = "localhost:8080"
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: bobToken})
	d.write = time.Time{}.Add(1)
	panelHandler(p)(slog.New(slog.DiscardHandler)).ServeHTTP(d, req)
	if !d.write.IsZero() {
		t.Errorf("after a download the connection still has the deadline %v", d.write)
	}
}
