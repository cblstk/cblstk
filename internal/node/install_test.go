package node

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

const jarURL = "https://piston-data.mojang.com/v1/objects/20/server.jar"

// installFixture is a node whose downloads all reach handler, whatever host
// they name, and the server it installs.
type installFixture struct {
	*Local
	r      *fakeRunner
	events <-chan nodeapi.StateEvent
	srv    nodeapi.Server
	logged *bytes.Buffer // read it once the task has ended
}

func newInstallFixture(t *testing.T, cfg config, handler http.HandlerFunc) *installFixture {
	t.Helper()
	source := httptest.NewTLSServer(handler)
	t.Cleanup(source.Close)
	transport := source.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.ServerName = "example.com" // what its certificate names
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, source.Listener.Addr().String())
	}
	t.Cleanup(transport.CloseIdleConnections)
	f := &installFixture{logged: &bytes.Buffer{}}
	cfg.numCPU, cfg.ping, cfg.transport = 1, noPing, transport
	cfg.servers, cfg.log = t.TempDir(), slog.New(slog.NewTextHandler(f.logged, nil))
	f.Local, f.r, f.events = newTestNodeWith(t, cfg)
	f.srv = testServer(1)
	f.srv.Dir = filepath.Join(cfg.servers, "1")
	return f
}

// serve is a source that answers every request with body.
func serve(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
}

func download(t *testing.T, url, file, hash string) nodeapi.Download {
	t.Helper()
	d, err := nodeapi.ParseDownload(url, file, hash)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// install runs an install of d to its end and returns how it went.
func (f *installFixture) install(t *testing.T, d nodeapi.Download) nodeapi.LastTask {
	t.Helper()
	if err := f.InstallServer(t.Context(), f.srv, d); err != nil {
		t.Fatalf("InstallServer: %v", err)
	}
	last := waitTask(t, f.Local, f.srv.ID).Last
	if last.Task != nodeapi.TaskInstall || last.At.IsZero() {
		t.Errorf("last task = %+v, want the install", last)
	}
	return last
}

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	if data, err := os.ReadFile(path); err != nil || string(data) != want {
		t.Errorf("%s = %q, %v; want %q", filepath.Base(path), data, err, want)
	}
}

func TestInstallServer(t *testing.T) {
	const body = "a jar"
	hashes := map[string]string{
		"sha1":    fmt.Sprintf("sha1:%x", sha1.Sum([]byte(body))),
		"sha256":  fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body))),
		"no hash": "",
	}
	for name, hash := range hashes {
		t.Run(name, func(t *testing.T) {
			var asked, agent string
			f := newInstallFixture(t, config{}, func(w http.ResponseWriter, r *http.Request) {
				asked, agent = "https://"+r.Host+r.URL.Path, r.UserAgent()
				serve(body)(w, r)
			})

			if last := f.install(t, download(t, jarURL, "new.jar", hash)); last.Failed {
				t.Fatalf("the install failed: %s", f.logged)
			}

			if asked != jarURL || !strings.HasPrefix(agent, "cblstk (") {
				t.Errorf("the source was asked for %s by %q, want %s by cblstk", asked, agent, jarURL)
			}
			if got := files(t, f.srv.Dir); !slices.Equal(got, []string{"eula.txt", "new.jar"}) {
				t.Errorf("files = %q, want the jar and eula.txt", got)
			}
			wantFile(t, filepath.Join(f.srv.Dir, "new.jar"), body)
			wantFile(t, filepath.Join(f.srv.Dir, "eula.txt"), "eula=true\n")
			if info, err := os.Stat(f.srv.Dir); err != nil || info.Mode().Perm() != 0o700 {
				t.Errorf("the server's directory: %v, %v; want mode 0700", info.Mode(), err)
			}
		})
	}
}

func TestInstallServerIntoAnExistingDirectory(t *testing.T) {
	f := newInstallFixture(t, config{}, serve("the new build"))
	if err := os.MkdirAll(filepath.Join(f.srv.Dir, "world"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"eula.txt": "eula=false\n", "server.jar": "the old build", "old.jar.cblstk-part": "cut short by a crash",
	} {
		if err := os.WriteFile(filepath.Join(f.srv.Dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if last := f.install(t, download(t, jarURL, "server.jar", "")); last.Failed {
		t.Fatalf("the install failed: %s", f.logged)
	}

	wantFile(t, filepath.Join(f.srv.Dir, "server.jar"), "the new build")
	wantFile(t, filepath.Join(f.srv.Dir, "eula.txt"), "eula=false\n") // the server's own answer stays
	if got := files(t, f.srv.Dir); !slices.Equal(got, []string{"eula.txt", "server.jar", "world"}) {
		t.Errorf("files = %q, want no part file and the world kept", got)
	}
}

// TestInstallServerRedirects: Fabric's and the mavens' files
// may move between the loaders' own hosts, and nowhere else.
func TestInstallServerRedirects(t *testing.T) {
	tests := []struct {
		name, to   string
		wantFailed bool
	}{
		{name: "another host of a loader", to: "https://maven.neoforged.net/moved.jar"},
		{name: "a host of none", to: "https://example.com/moved.jar", wantFailed: true},
		{name: "plain http", to: "http://piston-data.mojang.com/moved.jar", wantFailed: true},
		{name: "itself, for ever", to: jarURL, wantFailed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var asked []string
			f := newInstallFixture(t, config{}, func(w http.ResponseWriter, r *http.Request) {
				asked = append(asked, r.Host)
				if r.URL.Path == "/moved.jar" {
					serve("moved")(w, r)
					return
				}
				http.Redirect(w, r, tt.to, http.StatusFound)
			})

			last := f.install(t, download(t, jarURL, "server.jar", ""))

			if last.Failed != tt.wantFailed {
				t.Errorf("failed = %t, want %t: %s", last.Failed, tt.wantFailed, f.logged)
			}
			if tt.wantFailed && slices.Contains(asked, "example.com") {
				t.Error("the node asked a host it may not")
			}
			if tt.to == jarURL && len(asked) != maxRedirects+1 {
				t.Errorf("the node followed %d redirects, want %d", len(asked)-1, maxRedirects)
			}
			if got := files(t, f.srv.Dir); tt.wantFailed && len(got) != 0 {
				t.Errorf("files after the failure = %q, want none", got)
			}
		})
	}
}

func TestInstallServerFailuresKeepTheOldJar(t *testing.T) {
	tests := []struct {
		name    string
		cfg     config
		handler http.HandlerFunc
		hash    string
	}{
		{name: "another sha1", handler: serve("tampered"), hash: fmt.Sprintf("sha1:%x", sha1.Sum([]byte("a jar")))},
		{name: "another sha256", handler: serve("tampered"), hash: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("a jar")))},
		{name: "over the cap", cfg: config{installMax: 7}, handler: serve("8 bytes.")},
		{name: "not found", handler: http.NotFound},
		{name: "slower than the timeout", cfg: config{installTimeout: 50 * time.Millisecond}, handler: func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("half"))
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		}},
		{name: "cut short", handler: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("half"))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newInstallFixture(t, tt.cfg, tt.handler)
			if err := os.Mkdir(f.srv.Dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.srv.Dir, "server.jar"), []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}

			if last := f.install(t, download(t, jarURL, "server.jar", tt.hash)); !last.Failed {
				t.Error("the install did not fail")
			}

			if got := files(t, f.srv.Dir); !slices.Equal(got, []string{"server.jar"}) {
				t.Errorf("files = %q, want only the old jar", got)
			}
			wantFile(t, filepath.Join(f.srv.Dir, "server.jar"), "old")
			if !strings.Contains(f.logged.String(), "install") {
				t.Errorf("log = %q, want the failed install", f.logged)
			}
		})
	}
}

func TestInstallServerAtTheCap(t *testing.T) {
	f := newInstallFixture(t, config{installMax: 8}, serve("8 bytes."))
	if last := f.install(t, download(t, jarURL, "server.jar", "")); last.Failed {
		t.Errorf("the install failed: %s", f.logged)
	}
}

// TestInstallServerStaysInTheServersDirectory: nothing is downloaded for, or
// made in, a directory that is not a server's.
func TestInstallServerStaysInTheServersDirectory(t *testing.T) {
	outside := t.TempDir()
	tests := map[string]func(servers string) string{
		"the servers directory itself": func(servers string) string { return servers },
		"beside it":                    func(servers string) string { return filepath.Join(servers, "..", "elsewhere") },
		"a relative path":              func(string) string { return "1" },
		"a symlink out of it": func(servers string) string {
			if err := os.Symlink(outside, filepath.Join(servers, "link")); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(servers, "link")
		},
	}
	for name, dir := range tests {
		t.Run(name, func(t *testing.T) {
			asked := false
			f := newInstallFixture(t, config{}, func(http.ResponseWriter, *http.Request) { asked = true })
			f.srv.Dir = dir(f.cfg.servers)

			if last := f.install(t, download(t, jarURL, "server.jar", "")); !last.Failed {
				t.Error("the install did not fail")
			}

			if asked {
				t.Error("the node downloaded a jar it had no place for")
			}
			if got := files(t, outside); len(got) != 0 {
				t.Errorf("files outside = %q", got)
			}
		})
	}
}

func TestAnInstallKeepsTheServerBusyUntilItEnds(t *testing.T) {
	release := make(chan struct{})
	f := newInstallFixture(t, config{}, func(w http.ResponseWriter, r *http.Request) {
		<-release
		serve("a jar")(w, r)
	})
	d := download(t, jarURL, "server.jar", "")
	if err := f.InstallServer(t.Context(), f.srv, d); err != nil {
		t.Fatal(err)
	}

	if err := f.StartServer(t.Context(), f.srv); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("StartServer = %v, want ErrBusy", err)
	}
	if err := f.InstallServer(t.Context(), f.srv, d); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("a second InstallServer = %v, want ErrBusy", err)
	}
	if b := backups(t, f.Local, 1); b.Task != nodeapi.TaskInstall {
		t.Errorf("task = %q, want install", b.Task)
	}
	close(release)
	waitTask(t, f.Local, 1)
	if err := f.StartServer(t.Context(), f.srv); err != nil {
		t.Errorf("StartServer after the install: %v", err)
	}
}

func TestInstallServerRefusesAServerWithAProcessAndAClosedNode(t *testing.T) {
	f := newInstallFixture(t, config{}, serve("a jar"))
	d := download(t, jarURL, "server.jar", "")
	if err := f.StartServer(t.Context(), f.srv); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, f.events, 1, nodeapi.StateStopped, nodeapi.StateStarting)

	if err := f.InstallServer(t.Context(), f.srv, d); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("InstallServer while starting = %v, want ErrBusy", err)
	}
	f.r.last().emit(doneLine)
	wantEvent(t, f.events, 1, nodeapi.StateStarting, nodeapi.StateRunning)
	if err := f.InstallServer(t.Context(), f.srv, d); !errors.Is(err, nodeapi.ErrRunning) {
		t.Errorf("InstallServer while running = %v, want ErrRunning", err)
	}
	f.r.last().exit(0, nil)
	if err := f.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.InstallServer(t.Context(), f.srv, d); !errors.Is(err, ErrClosed) {
		t.Errorf("InstallServer after Shutdown = %v, want ErrClosed", err)
	}
	if got := files(t, f.srv.Dir); len(got) != 0 {
		t.Errorf("files = %q, want none", got)
	}
}

func TestShutdownEndsAnInstall(t *testing.T) {
	asked := make(chan struct{})
	f := newInstallFixture(t, config{}, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("half"))
		_ = http.NewResponseController(w).Flush()
		close(asked)
		<-r.Context().Done()
	})
	if err := f.InstallServer(t.Context(), f.srv, download(t, jarURL, "server.jar", "")); err != nil {
		t.Fatal(err)
	}
	<-asked

	if err := f.Shutdown(t.Context()); err != nil {
		t.Errorf("Shutdown: %v", err)
	}

	if got := files(t, f.srv.Dir); len(got) != 0 {
		t.Errorf("files after the cut install = %q, want none", got)
	}
}

// TestBadDownloads checks that the end of a bad download gives nothing but an
// error. A body may end cleanly after the node gave up on it: only now and
// then does TestShutdownEndsAnInstall meet that.
func TestBadDownloads(t *testing.T) {
	alive := func() error { return nil }
	const sha1OfOther = "sha1:0beec7b5ea3f0fdbc95d0dd47f3c5bc275da8a33"
	for _, tt := range []struct {
		name string
		give checkedReader
		want string
	}{
		{name: "cut short", give: checkedReader{cut: func() error { return context.Canceled }, left: 100}, want: "canceled"},
		{name: "too big", give: checkedReader{cut: alive, left: 3}, want: "too big"},
		{name: "another file", give: checkedReader{cut: alive, left: 100, want: sha1OfOther}, want: "hash"},
	} {
		tt.give.r, tt.give.sum = iotest.DataErrReader(strings.NewReader("half")), newHash(tt.give.want)
		if n, err := tt.give.Read(make([]byte, 10)); n != 0 || err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: Read = %d, %v; want 0 and an error with %q", tt.name, n, err, tt.want)
		}
	}
}

// TestWhyAServerEndedIsLogged checks that the log has what the console leaves
// out.
func TestWhyAServerEndedIsLogged(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want string // "" for nothing
	}{
		{name: "a crash", want: ""},
		{name: "a failure of the runner", err: errors.New("open /data/servers/1: no such file"), want: "/data/servers/1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newInstallFixture(t, config{}, serve(""))
			if err := f.StartServer(t.Context(), f.srv); err != nil {
				t.Fatal(err)
			}
			wantEvent(t, f.events, 1, nodeapi.StateStopped, nodeapi.StateStarting)
			f.r.last().exit(1, tt.err)
			wantEvent(t, f.events, 1, nodeapi.StateStarting, nodeapi.StateCrashed)
			if got := f.logged.String(); (got == "") != (tt.want == "") || !strings.Contains(got, tt.want) {
				t.Errorf("log = %q, want %q in it", got, tt.want)
			}
		})
	}
}
