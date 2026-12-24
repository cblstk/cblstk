package panel

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// The fake node's files: f.files holds each file's content by its path, and
// a folder as a path that ends in a slash. Every call is a task.

func (f *fakeNode) ListFiles(_ context.Context, s nodeapi.Server, dir nodeapi.FilePath) (nodeapi.FileList, error) {
	if err := f.task("list %d %s", s.ID, dir); err != nil {
		return nodeapi.FileList{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var l nodeapi.FileList
	for _, name := range slices.Sorted(maps.Keys(f.files)) {
		e := nodeapi.FileEntry{Name: strings.TrimSuffix(name, "/"), Kind: nodeapi.KindFile, Size: int64(len(f.files[name]))}
		if e.Name != name {
			e.Kind = nodeapi.KindFolder
		}
		if dir.IsRoot() && !strings.Contains(e.Name, "/") {
			l.Entries = append(l.Entries, e)
		}
	}
	return l, nil
}

func (f *fakeNode) SumFiles(_ context.Context, s nodeapi.Server, dir nodeapi.FilePath) ([]nodeapi.FileSum, error) {
	if err := f.task("sums %d %s", s.ID, dir); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var l []nodeapi.FileSum
	found := false
	for _, path := range slices.Sorted(maps.Keys(f.files)) {
		name, ok := strings.CutPrefix(path, dir.String()+"/")
		found = found || ok
		if ok && name != "" && !strings.Contains(name, "/") {
			l = append(l, nodeapi.FileSum{Name: name, Size: int64(len(f.files[path])), SHA512: sum512(f.files[path])})
		}
	}
	if !found {
		return nil, nodeapi.ErrNoFile
	}
	return l, nil
}

// InstallFiles records what it is handed.
func (f *fakeNode) InstallFiles(_ context.Context, s nodeapi.Server, files []nodeapi.FileInstall) error {
	f.mu.Lock()
	f.installs = append(f.installs, files...)
	f.mu.Unlock()
	return f.task("content %d %d", s.ID, len(files))
}

func sum512(content string) string { return fmt.Sprintf("%x", sha512.Sum512([]byte(content))) }

func (f *fakeNode) ReadFile(_ context.Context, s nodeapi.Server, p nodeapi.FilePath, open nodeapi.FileSink) error {
	if err := f.task("read %d %s", s.ID, p); err != nil {
		return err
	}
	f.mu.Lock()
	content, ok := f.files[p.String()]
	f.mu.Unlock()
	if !ok {
		return nodeapi.ErrNoFile
	}
	w, err := open(int64(len(content)))
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, content)
	return err
}

func (f *fakeNode) WriteFile(_ context.Context, s nodeapi.Server, p nodeapi.FilePath, rule nodeapi.WriteRule, content io.Reader) error {
	if err := f.task("write %d %s", s.ID, p); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	have, ok := f.files[p.String()]
	switch {
	case ok && rule == nodeapi.WriteRule{}:
		return nodeapi.ErrFileExists
	case rule.Sum != "" && (!ok || rule.Sum != sumOf(have)):
		return nodeapi.ErrFileChanged
	}
	data, err := io.ReadAll(content)
	if err != nil {
		return err
	}
	if f.files == nil {
		f.files = map[string]string{}
	}
	f.files[p.String()] = string(data)
	return nil
}

func (f *fakeNode) MakeDir(_ context.Context, s nodeapi.Server, p nodeapi.FilePath) error {
	return f.task("mkdir %d %s", s.ID, p)
}

func (f *fakeNode) MoveFile(_ context.Context, s nodeapi.Server, from, to nodeapi.FilePath) error {
	return f.task("move %d %s %s", s.ID, from, to)
}

func (f *fakeNode) RemoveFile(_ context.Context, s nodeapi.Server, p nodeapi.FilePath) error {
	err := f.task("remove %d %s", s.ID, p)
	if strings.HasSuffix(p.String(), ".jar") {
		err = cmp.Or(err, f.removeErr)
	}
	return err
}

func sumOf(content string) string {
	s := sha256.Sum256([]byte(content))
	return hex.EncodeToString(s[:])
}

func filePath(t *testing.T, s string) nodeapi.FilePath {
	t.Helper()
	p, err := nodeapi.ParseFilePath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// withFiles is an edit fixture whose server 1 has files.
func withFiles(t *testing.T, files map[string]string) *fixture {
	t.Helper()
	f := newEditFixture(t)
	f.node.files = files
	return f
}

const auditRows = `SELECT coalesce(group_concat(user_id || '|' || action || '|' || detail, ','), '')
	FROM (SELECT * FROM audit_log ORDER BY id)`

// TestFileActions goes through what an owner does with files: each action
// reaches the node once, and what changes or leaves the server is audited.
func TestFileActions(t *testing.T) {
	f := withFiles(t, map[string]string{"mods/a.jar": "jar", "eula.txt": "eula=true\n"})
	ctx, owner := t.Context(), accessActors["owner"]
	a, b := filePath(t, "mods/a.jar"), filePath(t, "mods/b.jar")
	var out strings.Builder
	size := int64(0)

	l, err := f.svc.Files(ctx, owner, 1, nodeapi.FilePath{})
	if err != nil || len(l.Entries) != 1 || l.Entries[0].Name != "eula.txt" {
		t.Errorf("Files = %+v, %v", l, err)
	}
	if err := f.svc.Download(ctx, owner, 1, a, func(n int64) (io.Writer, error) { size = n; return &out, nil }); err != nil || out.String() != "jar" || size != 3 {
		t.Errorf("Download = %q of %d bytes, %v", out.String(), size, err)
	}
	if err := f.svc.Upload(ctx, owner, 1, b, false, strings.NewReader("new")); err != nil || f.node.files["mods/b.jar"] != "new" {
		t.Errorf("Upload wrote %q, %v", f.node.files["mods/b.jar"], err)
	}
	if err := f.svc.Upload(ctx, owner, 1, b, false, strings.NewReader("newer")); !errors.Is(err, nodeapi.ErrFileExists) {
		t.Errorf("Upload over a file: %v, want ErrFileExists", err)
	}
	if err := f.svc.Upload(ctx, owner, 1, b, true, strings.NewReader("newer")); err != nil || f.node.files["mods/b.jar"] != "newer" {
		t.Errorf("Upload that replaces wrote %q, %v", f.node.files["mods/b.jar"], err)
	}
	if err := f.svc.MakeDir(ctx, owner, 1, filePath(t, "plugins")); err != nil {
		t.Errorf("MakeDir: %v", err)
	}
	if err := f.svc.MoveFile(ctx, owner, 1, a, filePath(t, "a.jar")); err != nil {
		t.Errorf("MoveFile: %v", err)
	}
	if err := f.svc.RemoveFile(ctx, owner, 1, b); err != nil {
		t.Errorf("RemoveFile: %v", err)
	}

	wantTasks := []string{
		"list 1 ", "read 1 mods/a.jar", "write 1 mods/b.jar", "write 1 mods/b.jar", "write 1 mods/b.jar",
		"mkdir 1 plugins", "move 1 mods/a.jar a.jar", "remove 1 mods/b.jar",
	}
	if !slices.Equal(f.node.tasks, wantTasks) {
		t.Errorf("node calls = %q, want %q", f.node.tasks, wantTasks)
	}
	want := "2|file_download|mods/a.jar,2|file_write|mods/b.jar,2|file_write|mods/b.jar," +
		"2|folder_create|plugins,2|file_move|mods/a.jar to a.jar,2|file_delete|mods/b.jar"
	if got := scalar(t, f.db, auditRows); got != want {
		t.Errorf("audit rows = %q, want %q", got, want)
	}
}

func TestADownloadNobodyTookIsNotAudited(t *testing.T) {
	f := withFiles(t, map[string]string{"a": "1"})
	refuse := func(int64) (io.Writer, error) { return nil, nodeapi.ErrFileTooBig }
	if err := f.svc.Download(t.Context(), accessActors["owner"], 1, filePath(t, "a"), refuse); !errors.Is(err, nodeapi.ErrFileTooBig) {
		t.Errorf("Download: %v, want the sink's error", err)
	}
	if got := scalar(t, f.db, auditRows); got != "" {
		t.Errorf("audit rows = %q, want none", got)
	}
}

func TestEditText(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		wantText string
		typed    string // as a browser sends it: every line ends in \r\n
		want     string
	}{
		{name: "unix lines", file: "a\nb\n", wantText: "a\nb\n", typed: "a\r\nc\r\n", want: "a\nc\n"},
		{name: "windows lines", file: "a\r\nb\r\n", wantText: "a\nb\n", typed: "a\r\nc\r\n", want: "a\r\nc\r\n"},
		{name: "both", file: "a\r\nb\n", wantText: "a\nb\n", typed: "a\r\nb\r\n", want: "a\nb\n"},
		{name: "not only ASCII", file: "süß", wantText: "süß", typed: "süßer", want: "süßer"},
		{name: "one windows line", file: "a\r\n", wantText: "a\n", typed: "b\r\n", want: "b\r\n"},
		{name: "no line ends yet", file: "a", wantText: "a", typed: "a\r\nb", want: "a\nb"},
		{name: "empty", file: "", wantText: "", typed: "x", want: "x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := withFiles(t, map[string]string{"a.txt": tt.file})
			ctx, owner, p := t.Context(), accessActors["owner"], filePath(t, "a.txt")

			text, err := f.svc.OpenText(ctx, owner, 1, p)
			if err != nil || text.Content != tt.wantText {
				t.Fatalf("OpenText = %+v, %v; want %q", text, err, tt.wantText)
			}
			text.Content = tt.typed
			if err := f.svc.SaveText(ctx, owner, 1, p, text); err != nil {
				t.Fatalf("SaveText: %v", err)
			}

			if got := f.node.files["a.txt"]; got != tt.want {
				t.Errorf("the file = %q, want %q", got, tt.want)
			}
			if got := scalar(t, f.db, auditRows); got != "2|file_write|a.txt" {
				t.Errorf("audit rows = %q", got)
			}
		})
	}
}

func TestOpenTextRefuses(t *testing.T) {
	tests := []struct {
		name string
		file string
		want error
	}{
		{name: "at the limit", file: strings.Repeat("x", MaxTextBytes)},
		{name: "over the limit", file: strings.Repeat("x", MaxTextBytes+1), want: nodeapi.ErrFileTooBig},
		{name: "not UTF-8", file: "s\xfc", want: ErrNotText},
		{name: "a zero byte", file: "a\x00b", want: ErrNotText},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := withFiles(t, map[string]string{"a": tt.file})
			if _, err := f.svc.OpenText(t.Context(), accessActors["owner"], 1, filePath(t, "a")); !errors.Is(err, tt.want) {
				t.Errorf("OpenText: %v, want %v", err, tt.want)
			}
		})
	}
}

func TestSaveTextRefuses(t *testing.T) {
	p := filePath(t, "a")
	tests := []struct {
		name string
		give Text
		want error
	}{
		{name: "a file that changed", give: Text{Content: "new", Sum: sumOf("before")}, want: nodeapi.ErrFileChanged},
		{name: "no sum", give: Text{Content: "new"}, want: nodeapi.ErrFileChanged},
		{name: "too long", give: Text{Content: strings.Repeat("x", MaxTextBytes+1), Sum: sumOf("now")}, want: nodeapi.ErrFileTooBig},
		{name: "not text", give: Text{Content: "\x00", Sum: sumOf("now")}, want: ErrNotText},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := withFiles(t, map[string]string{"a": "now"})
			if err := f.svc.SaveText(t.Context(), accessActors["owner"], 1, p, tt.give); !errors.Is(err, tt.want) {
				t.Errorf("SaveText: %v, want %v", err, tt.want)
			}
			if got := f.node.files["a"]; got != "now" {
				t.Errorf("the file = %q, want it as it was", got)
			}
			if got := scalar(t, f.db, auditRows); got != "" {
				t.Errorf("audit rows = %q, want none", got)
			}
		})
	}
}

// TestAnUploadIsAuditedWhenItsBrowserLeaves: leaving once the last byte is
// sent hides nothing.
func TestAnUploadIsAuditedWhenItsBrowserLeaves(t *testing.T) {
	f := withFiles(t, nil)
	ctx, leave := context.WithCancel(t.Context())
	content := readerFunc(func([]byte) (int, error) { leave(); return 0, io.EOF })

	if err := f.svc.Upload(ctx, accessActors["owner"], 1, filePath(t, "a.jar"), false, content); err != nil {
		t.Fatalf("Upload: %v", err)
	}

	if got := scalar(t, f.db, auditRows); got != "2|file_write|a.jar" {
		t.Errorf("audit rows = %q, want the upload", got)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(b []byte) (int, error) { return f(b) }
