package systemd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

func filePath(t *testing.T, s string) nodeapi.FilePath {
	t.Helper()
	p, err := nodeapi.ParseFilePath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// sinkTo is a FileSink that keeps the size and writes to out.
func sinkTo(out io.Writer, size *int64) nodeapi.FileSink {
	return func(n int64) (io.Writer, error) { *size = n; return out, nil }
}

func TestRunnerListsAndReadsFiles(t *testing.T) {
	f := newFakeSystemd(t)
	writeFiles(t, f.world(3), map[string]string{"config/a.toml": "x = 1\n", "empty": ""})
	r := f.runner()
	tests := []struct {
		name string
		req  world.Request
		want string
	}{
		{name: "a file", req: world.Request{Op: world.OpRead, Path: filePath(t, "config/a.toml")}, want: "x = 1\n"},
		{name: "an empty file", req: world.Request{Op: world.OpRead, Path: filePath(t, "empty")}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			size := int64(-1)
			if err := r.File(t.Context(), runner.Spec{ID: 3}, tt.req, nil, sinkTo(&out, &size)); err != nil {
				t.Fatalf("File: %v", err)
			}
			if out.String() != tt.want || size != int64(len(tt.want)) {
				t.Errorf("read %q, %d bytes said; want %q", out.String(), size, tt.want)
			}
		})
	}
	var out bytes.Buffer
	var size int64
	if err := r.File(t.Context(), runner.Spec{ID: 3}, world.Request{Op: world.OpList}, nil, sinkTo(&out, &size)); err != nil {
		t.Fatalf("list: %v", err)
	}
	var l nodeapi.FileList
	if err := json.Unmarshal(out.Bytes(), &l); err != nil || len(l.Entries) != 2 || l.Entries[0].Name != "config" {
		t.Errorf("list = %+v, %v", l, err)
	}
	if got := f.callsOf("stop"); len(got) != 0 {
		t.Errorf("stops = %q, want the files unit to end by itself", got)
	}
}

func TestRunnerChangesFiles(t *testing.T) {
	f := newFakeSystemd(t)
	writeFiles(t, f.world(3), map[string]string{"mods/a.jar": "a", "gone.txt": ""})
	big := strings.Repeat("0123456789", 100_000) // many chunks
	steps := []struct {
		req     world.Request
		content string
	}{
		{req: world.Request{Op: world.OpMakeDir, Path: filePath(t, "plugins")}},
		{req: world.Request{Op: world.OpMove, Path: filePath(t, "mods/a.jar"), To: filePath(t, "plugins/<b>.jar")}},
		{req: world.Request{Op: world.OpRemove, Path: filePath(t, "gone.txt")}},
		{req: world.Request{Op: world.OpWrite, Path: filePath(t, "mods/big.jar")}, content: big},
		{req: world.Request{Op: world.OpWrite, Path: filePath(t, "mods/empty")}},
	}
	for _, s := range steps {
		if err := f.runner().File(t.Context(), runner.Spec{ID: 3}, s.req, strings.NewReader(s.content), nil); err != nil {
			t.Fatalf("%s %s: %v", s.req.Op, s.req.Path, err)
		}
	}
	wantTree(t, f.world(3), map[string]string{"plugins/<b>.jar": "a", "mods/big.jar": big, "mods/empty": ""})
}

// TestRunnerAppliesAnUpdate, whose content is far more than a request line
// holds, and gets why one is refused.
func TestRunnerAppliesAnUpdate(t *testing.T) {
	f := newFakeSystemd(t)
	writeFiles(t, f.world(3), map[string]string{"dir/b": "b"})
	want := map[string]string{"dir/b": "b", world.ModpackMarker: "newversi"}
	var u world.Update
	var contents strings.Builder
	for i := range 500 {
		name, content := fmt.Sprintf("config/a-rather-long-name-%d.toml", i), fmt.Sprintf("content %d", i)
		u.Changes = append(u.Changes, world.Change{Path: filePath(t, name), Sum: fmt.Sprintf("%x", sha512.Sum512([]byte(content))), Size: int64(len(content))})
		contents.WriteString(content)
		want[name] = content
	}
	u.Version = "newversi"
	apply := func(u world.Update, contents string) error {
		content, err := u.Content(strings.NewReader(contents))
		if err != nil {
			t.Fatal(err)
		}
		return f.runner().File(t.Context(), runner.Spec{ID: 3}, world.Request{Op: world.OpApply}, content, nil)
	}

	if err := apply(u, contents.String()); err != nil {
		t.Fatalf("File: %v", err)
	}
	wantTree(t, f.world(3), want)

	folder := world.Update{Version: "other", Changes: []world.Change{{Path: filePath(t, "dir"), Sum: fmt.Sprintf("%x", sha512.Sum512(nil))}}}
	if err := apply(folder, ""); !errors.Is(err, nodeapi.ErrNotFile) {
		t.Errorf("a folder in the way: %v, want ErrNotFile", err)
	}
	wantTree(t, f.world(3), want)
}

// TestRunnerFileRefusals is every answer a files unit gives: the node gets
// the same error the process runner gives, and the unit has not failed.
func TestRunnerFileRefusals(t *testing.T) {
	tests := []struct {
		name string
		req  world.Request
		want error
	}{
		{name: "no file", req: world.Request{Op: world.OpRead, Path: filePath(t, "nope")}, want: nodeapi.ErrNoFile},
		{name: "not a file", req: world.Request{Op: world.OpRead, Path: filePath(t, "dir")}, want: nodeapi.ErrNotFile},
		{name: "not a folder", req: world.Request{Op: world.OpList, Path: filePath(t, "a.txt")}, want: nodeapi.ErrNotFolder},
		{name: "exists", req: world.Request{Op: world.OpWrite, Path: filePath(t, "a.txt")}, want: nodeapi.ErrFileExists},
		{name: "changed", req: world.Request{Op: world.OpWrite, Path: filePath(t, "a.txt"), Rule: nodeapi.WriteRule{Sum: "00"}}, want: nodeapi.ErrFileChanged},
		{name: "running", req: world.Request{Op: world.OpRemove, Path: filePath(t, "a.txt"), Running: true}, want: nodeapi.ErrRunning},
		{name: "a name of cblstk's", req: world.Request{Op: world.OpRemove, Path: filePath(t, templateMarker)}, want: nodeapi.ErrInvalidFilePath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeSystemd(t)
			files := map[string]string{"a.txt": "a", "dir/b": "b", templateMarker: ""}
			writeFiles(t, f.world(3), files)
			content := readerFunc(func([]byte) (int, error) {
				t.Error("the content was read before the refusal")
				return 0, io.EOF
			})

			err := f.runner().File(t.Context(), runner.Spec{ID: 3}, tt.req, content, sinkTo(io.Discard, new(int64)))

			if !errors.Is(err, tt.want) {
				t.Errorf("File: %v, want %v", err, tt.want)
			}
			if err != nil && strings.Contains(err.Error(), "journal") {
				t.Errorf("File: %v: a refusal is no failure of the unit", err)
			}
			wantTree(t, f.world(3), files)
		})
	}
}

// TestAnswersCarryEveryRefusal is for the two refusals a test can't bring
// about in a real world: a full disk and 1 GiB.
func TestAnswersCarryEveryRefusal(t *testing.T) {
	for _, want := range []error{nodeapi.ErrNoSpace, nodeapi.ErrFileTooBig} {
		line, failure := answerLine(0, errors.Join(errors.New("write x"), want))
		if failure != nil {
			t.Errorf("%v counts as a failure of the unit: %v", want, failure)
		}
		if _, refusal, err := parseAnswer(line); !errors.Is(refusal, want) || err != nil {
			t.Errorf("%q = %v, %v; want %v", line, refusal, err, want)
		}
	}
	line, failure := answerLine(0, io.ErrClosedPipe)
	if _, _, err := parseAnswer(line); failure == nil || err == nil {
		t.Errorf("another error: %q, %v; want the unit and the answer to fail", line, failure)
	}
}

func TestParseAnswerRefuses(t *testing.T) {
	for _, line := range []string{"", "ok\n", "ok -1\n", "ok x\n", "ok 1 2\n", "error\n", "error what\n", "yes 1\n"} {
		if size, refusal, err := parseAnswer(line); err == nil {
			t.Errorf("parseAnswer(%q) = %d, %v; want an error", line, size, refusal)
		}
	}
}

// TestRunnerNeverTakesACutUploadForAWholeOne is a browser that goes away
// in the middle of an upload.
func TestRunnerNeverTakesACutUploadForAWholeOne(t *testing.T) {
	f := newFakeSystemd(t)
	writeFiles(t, f.world(3), map[string]string{"a.txt": "a"})
	gone := errors.New("the browser went away")
	req := world.Request{Op: world.OpWrite, Path: filePath(t, "a.txt"), Rule: nodeapi.WriteRule{Replace: true}}

	err := f.runner().File(t.Context(), runner.Spec{ID: 3}, req, io.MultiReader(strings.NewReader("half"), iotest.ErrReader(gone)), nil)

	if !errors.Is(err, gone) {
		t.Errorf("File: %v, want the content's error", err)
	}
	wantTree(t, f.world(3), map[string]string{"a.txt": "a"})
}

func TestRunnerFileStopsWithItsSink(t *testing.T) {
	f := newFakeSystemd(t)
	writeFiles(t, f.world(3), map[string]string{"big": strings.Repeat("x", 1<<20)})

	err := f.runner().File(t.Context(), runner.Spec{ID: 3}, world.Request{Op: world.OpRead, Path: filePath(t, "big")}, nil,
		func(int64) (io.Writer, error) { return nil, nodeapi.ErrFileTooBig })

	if !errors.Is(err, nodeapi.ErrFileTooBig) {
		t.Errorf("File: %v, want the sink's error", err)
	}
}

func TestRunnerFileStopsWithItsContext(t *testing.T) {
	f := newFakeSystemd(t)
	writeFiles(t, f.world(3), nil)
	if err := os.MkdirAll(f.world(3), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	content := readerFunc(func(b []byte) (int, error) { cancel(); return len(b), nil })

	err := f.runner().File(ctx, runner.Spec{ID: 3}, world.Request{Op: world.OpWrite, Path: filePath(t, "x")}, content, nil)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("File: %v, want context.Canceled", err)
	}
	if _, err := os.Lstat(filepath.Join(f.world(3), "x")); err == nil {
		t.Error("the file is there after all")
	}
}

// TestFilesHelperChecksTheRequestItself: the helper trusts no path only
// because the node sent it.
func TestFilesHelperChecksTheRequestItself(t *testing.T) {
	for _, line := range []string{
		`file {"Op":"read","Path":"../../secret"}`,
		`file {"Op":"read"`,
		`file {"Op":"read","Path":"` + strings.Repeat("x", maxFilesLine) + `"}`,
		`file {"Op":"chmod","Path":"a"}`,
	} {
		h := newFilesHelper(t, map[string]string{jar: "jar"})
		r := runHelper(t, h)
		conn := filesConn(t, h)
		readUntil(t, conn, "\n")
		send(t, conn, line+"\n")

		if err := r.wait(t); err == nil {
			t.Errorf("Run: no error for %.40q", line)
		}
	}
}

// serve has serveFile do req in a folder with a.txt, "hello", in it.
func serve(t *testing.T, w io.Writer, req world.Request, content string) (dir string, err error) {
	t.Helper()
	dir = t.TempDir()
	writeFiles(t, dir, map[string]string{"a.txt": "hello"})
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	line, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return dir, serveFile(w, bufio.NewReader(strings.NewReader(content)), string(line), root)
}

// TestWhatTheHelperSends is every byte of it: one answer for each thing it
// is asked, and one before an upload may come.
func TestWhatTheHelperSends(t *testing.T) {
	tests := []struct {
		name    string
		req     world.Request
		content string
		want    string
	}{
		{name: "a read", req: world.Request{Op: world.OpRead, Path: filePath(t, "a.txt")}, want: "ok 5\nhello"},
		{name: "a folder", req: world.Request{Op: world.OpMakeDir, Path: filePath(t, "b")}, want: "ok 0\n"},
		{name: "a write", req: world.Request{Op: world.OpWrite, Path: filePath(t, "b")}, content: "2\r\nhi\r\n0\r\n", want: "ok 0\nok 0\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			if _, err := serve(t, &out, tt.req, tt.content); err != nil {
				t.Fatalf("serveFile: %v", err)
			}
			if out.String() != tt.want {
				t.Errorf("sent %q, want %q", out.String(), tt.want)
			}
		})
	}
}

// TestNothingIsWrittenForANodeThatIsGone: the answer that asks for the
// content can't be sent.
func TestNothingIsWrittenForANodeThatIsGone(t *testing.T) {
	req := world.Request{Op: world.OpWrite, Path: filePath(t, "a.txt"), Rule: nodeapi.WriteRule{Replace: true}}
	node, helper := net.Pipe()
	_ = node.Close()
	dir, err := serve(t, helper, req, "2\r\nhi\r\n0\r\n")
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("serveFile: %v, want io.ErrClosedPipe", err)
	}
	wantTree(t, dir, map[string]string{"a.txt": "hello"})
}

// TestAnUploadRefusedHalfway is a disk that fills up while it is written.
func TestAnUploadRefusedHalfway(t *testing.T) {
	node, helper := net.Pipe()
	defer func() { _ = node.Close() }()
	go func() {
		defer func() { _ = helper.Close() }()
		_, _ = io.Copy(io.Discard, httputil.NewChunkedReader(helper))
		line, _ := answerLine(0, nodeapi.ErrNoSpace)
		_, _ = io.WriteString(helper, line)
	}()

	refusal, err := sendFile(node, bufio.NewReader(node), strings.NewReader("content"))

	if !errors.Is(refusal, nodeapi.ErrNoSpace) || err != nil {
		t.Errorf("sendFile = %v, %v; want ErrNoSpace, and no failure of the unit", refusal, err)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(b []byte) (int, error) { return f(b) }
