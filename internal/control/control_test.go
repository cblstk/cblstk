package control

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// fakePanel records what it is asked, and answers with err.
type fakePanel struct {
	mu      sync.Mutex
	calls   []string
	created panel.CreateServer
	edit    panel.Edit
	server  panel.Server
	err     error
	status  []nodeapi.Backups // what Backups answers, one after the other
}

func (f *fakePanel) call(by panel.Actor, format string, args ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if by != panel.CLI {
		format = "NOT THE CLI: " + format
	}
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
	return f.err
}

func (f *fakePanel) Create(_ context.Context, by panel.Actor, cs panel.CreateServer) (panel.Server, error) {
	f.created = cs
	return f.server, f.call(by, "create %s", cs.Name)
}

func (f *fakePanel) Edit(_ context.Context, by panel.Actor, id int64, e panel.Edit) error {
	f.edit = e
	return f.call(by, "edit %d", id)
}

func (f *fakePanel) RetryInstall(_ context.Context, by panel.Actor, id int64) error {
	return f.call(by, "install %d", id)
}

func (f *fakePanel) Delete(_ context.Context, by panel.Actor, id int64, confirm string) error {
	return f.call(by, "delete %d %s", id, confirm)
}

func (f *fakePanel) Backups(_ context.Context, by panel.Actor, id int64) (nodeapi.Backups, error) {
	err := f.call(by, "status %d", id)
	if len(f.status) == 0 {
		return nodeapi.Backups{}, err
	}
	b := f.status[0]
	f.status = f.status[1:]
	return b, err
}

// start serves p on a fresh data directory, to connections uidOf says are
// from, and returns a client and what is logged.
func start(t *testing.T, p Panel, uidOf func(net.Conn) (int, bool)) (*Client, *bytes.Buffer) {
	t.Helper()
	data := t.TempDir()
	ln, err := net.Listen("unix", SocketPath(data))
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln, p, slog.New(slog.NewTextHandler(&logs, nil)), uidOf) }()
	c := NewClient(data)
	t.Cleanup(func() {
		c.http.CloseIdleConnections()
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return c, &logs
}

func TestCommands(t *testing.T) {
	create := panel.CreateServer{
		Name: "smp", Loader: loaders.Forge, Game: "26.3", JavaPath: "java", JavaArgs: []string{"-Dx=a b"},
		Port: 25570, MemLimitMB: 2048, Owner: "bob", AcceptEULA: true, AcceptUnstable: true,
	}
	edit := panel.Edit{Name: new("x"), Game: new("26.4"), JavaPath: new("j"), JavaArgs: &[]string{}, Port: new(1), MemLimitMB: new(2), AcceptUnstable: true}
	f := &fakePanel{server: panel.Server{ID: 3, Dir: "/data/servers/3"}}
	c, _ := start(t, f, peerUID)
	ctx := t.Context()

	id, dir, err := c.Create(ctx, create)
	if err != nil || id != 3 || dir != "/data/servers/3" {
		t.Errorf("Create = %d, %q, %v", id, dir, err)
	}
	if !reflect.DeepEqual(f.created, create) {
		t.Errorf("the panel was asked to create %+v, want %+v", f.created, create)
	}
	if err := errors.Join(c.Edit(ctx, 3, edit), c.Install(ctx, 3), c.WaitInstalled(ctx, 3), c.Delete(ctx, 3, "smp")); err != nil {
		t.Error(err)
	}
	if !reflect.DeepEqual(f.edit, edit) {
		t.Errorf("the panel was asked for %+v, want %+v", f.edit, edit)
	}
	if got, want := strings.Join(f.calls, ", "), "create smp, edit 3, install 3, status 3, delete 3 smp"; got != want {
		t.Errorf("the panel was asked %q, want %q", got, want)
	}
	// What is not changed stays out of the request.
	if err := c.Edit(ctx, 3, panel.Edit{Name: new("y")}); err != nil || !reflect.DeepEqual(f.edit, panel.Edit{Name: new("y")}) {
		t.Errorf("a rename asked for %+v, %v", f.edit, err)
	}
}

func TestErrors(t *testing.T) {
	f := &fakePanel{err: fmt.Errorf("delete server 3: %w", panel.ErrNotStopped)}
	c, logs := start(t, f, peerUID)
	if err := c.Delete(t.Context(), 3, "smp"); err == nil || err.Error() != panel.ErrNotStopped.Error() {
		t.Errorf("a refusal = %v, want its text", err)
	}
	if logs.Len() != 0 {
		t.Errorf("a refusal was logged: %s", logs)
	}
	f.err = errors.New("open /secret: denied")
	if err := c.Install(t.Context(), 3); err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "log") {
		t.Errorf("a failure = %v, want no cause and where it is", err)
	}
	if !strings.Contains(logs.String(), "/secret") {
		t.Errorf("logs = %q, want the cause", logs)
	}
	// The server exists, though its install was refused.
	f.err, f.server = nodeapi.ErrBusy, panel.Server{ID: 4}
	if id, _, err := c.Create(t.Context(), panel.CreateServer{}); id != 4 || err == nil {
		t.Errorf("Create = %d, %v; want server 4 and the refusal", id, err)
	}
}

func TestWaitInstalled(t *testing.T) {
	busy := nodeapi.Backups{Task: nodeapi.TaskInstall, Last: nodeapi.LastTask{Task: nodeapi.TaskInstall, Failed: true}}
	tests := []struct {
		name      string
		give      []nodeapi.Backups
		wantErr   error
		wantCalls int
	}{
		{name: "done", give: []nodeapi.Backups{busy, {Last: nodeapi.LastTask{Task: nodeapi.TaskInstall}}}, wantCalls: 2},
		{name: "failed", give: []nodeapi.Backups{busy, {Last: nodeapi.LastTask{Task: nodeapi.TaskInstall, Failed: true}}}, wantErr: ErrInstallFailed, wantCalls: 2},
		{name: "an older backup failed", give: []nodeapi.Backups{{Last: nodeapi.LastTask{Task: nodeapi.TaskBackup, Failed: true}}}, wantCalls: 1},
		{name: "backing up after a failed install", give: []nodeapi.Backups{{Task: nodeapi.TaskBackup, Last: nodeapi.LastTask{Task: nodeapi.TaskInstall, Failed: true}}}, wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakePanel{status: tt.give}
			c, _ := start(t, f, peerUID)
			if err := c.WaitInstalled(t.Context(), 3); !errors.Is(err, tt.wantErr) || len(f.calls) != tt.wantCalls {
				t.Errorf("WaitInstalled = %v after %d calls, want %v after %d", err, len(f.calls), tt.wantErr, tt.wantCalls)
			}
		})
	}
	f := &fakePanel{status: []nodeapi.Backups{busy, busy, busy}}
	c, _ := start(t, f, peerUID)
	ctx, cancel := context.WithTimeout(t.Context(), pollEvery/4)
	defer cancel()
	if err := c.WaitInstalled(ctx, 3); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("WaitInstalled past its time = %v", err)
	}
}

// TestOnlyItsOwnUser checks that nobody else gets to the panel, root
// included.
func TestOnlyItsOwnUser(t *testing.T) {
	for name, uidOf := range map[string]func(net.Conn) (int, bool){
		"another user": func(net.Conn) (int, bool) { return os.Getuid() + 1, true },
		"root":         func(net.Conn) (int, bool) { return 0, os.Getuid() != 0 },
		"unknown":      func(net.Conn) (int, bool) { return os.Getuid(), false },
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakePanel{}
			c, _ := start(t, f, uidOf)
			err := c.Delete(t.Context(), 3, "smp")
			if err == nil || !strings.Contains(err.Error(), "only the user cblstk runs as") || len(f.calls) != 0 {
				t.Errorf("Delete = %v after %q, want a refusal and no call", err, f.calls)
			}
		})
	}
	for name, conn := range map[string]net.Conn{"TCP": &net.TCPConn{}, "closed": &net.UnixConn{}} {
		if uid, ok := peerUID(conn); ok || uid != 0 {
			t.Errorf("a %s connection is from user %d, %v; want nobody", name, uid, ok)
		}
	}
}

func TestBadRequests(t *testing.T) {
	f := &fakePanel{}
	c, _ := start(t, f, peerUID)
	tests := []struct {
		name, method, path, body string
		want                     int
	}{
		{name: "no JSON", method: "POST", path: "/servers", body: "name=x", want: http.StatusBadRequest},
		{name: "an unknown field", method: "POST", path: "/servers/1/edit", body: `{"Admin":true}`, want: http.StatusBadRequest},
		{name: "too big", method: "POST", path: "/servers/1/delete", body: `{"confirm":"` + strings.Repeat("x", maxBody) + `"}`, want: http.StatusBadRequest},
		{name: "not an id", method: "POST", path: "/servers/x/install", want: http.StatusNotFound},
		{name: "id 0", method: "GET", path: "/servers/0/install", want: http.StatusNotFound},
		{name: "another method", method: "GET", path: "/servers/1/delete", want: http.StatusMethodNotAllowed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), tt.method, "http://cblstk"+tt.path, strings.NewReader(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := c.http.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tt.want || len(f.calls) != 0 {
				t.Errorf("status %d, calls %q; want %d and none", resp.StatusCode, f.calls, tt.want)
			}
		})
	}
}

func TestNotRunning(t *testing.T) {
	data := t.TempDir()
	c := NewClient(data)
	if err := c.Install(t.Context(), 1); !errors.Is(err, ErrNotRunning) {
		t.Errorf("without a socket: %v, want ErrNotRunning", err)
	}
	// What a cblstk that crashed leaves behind.
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: SocketPath(data), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	_ = ln.Close()
	if err := c.Install(t.Context(), 1); !errors.Is(err, ErrNotRunning) {
		t.Errorf("with a stale socket: %v, want ErrNotRunning", err)
	}
}

func TestNotAllowedToConnect(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may connect to any socket")
	}
	data := t.TempDir()
	ln, err := net.Listen("unix", SocketPath(data))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.Chmod(SocketPath(data), 0); err != nil {
		t.Fatal(err)
	}
	if err := NewClient(data).Install(t.Context(), 1); err == nil || !strings.Contains(err.Error(), "as the user cblstk runs as") {
		t.Errorf("Install = %v, want who may do it", err)
	}
}

// TestStrangeAnswers checks that whatever is no plain success is an error.
func TestStrangeAnswers(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{name: "no JSON", status: http.StatusOK, body: "hello", want: "200 OK"},
		{name: "a status without a reason", status: http.StatusTeapot, body: "{}", want: "418"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := t.TempDir()
			ln, err := net.Listen("unix", SocketPath(data))
			if err != nil {
				t.Fatal(err)
			}
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})}
			go func() { _ = srv.Serve(ln) }()
			defer srv.Close()
			if err := NewClient(data).Install(t.Context(), 1); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Install = %v, want an error with %q", err, tt.want)
			}
		})
	}
}

func TestPathID(t *testing.T) {
	for give, want := range map[string]int64{"1": 1, "0": 0, "-3": 0, "x": 0} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.SetPathValue("id", give)
		if id, ok := pathID(httptest.NewRecorder(), r); id != want || ok != (want != 0) {
			t.Errorf("pathID of %q = %d, %v; want %d", give, id, ok, want)
		}
	}
}
