package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/control"
	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// controlledPanel stands in for the running cblstk's panel.
type controlledPanel struct {
	calls   []string
	created panel.CreateServer
	edit    panel.Edit
	err     error
	last    nodeapi.LastTask
}

func (p *controlledPanel) Create(_ context.Context, _ panel.Actor, cs panel.CreateServer) (panel.Server, error) {
	p.calls, p.created = append(p.calls, "create"), cs
	if p.err != nil && !errors.Is(p.err, nodeapi.ErrBusy) {
		return panel.Server{}, p.err
	}
	return panel.Server{ID: 3, Dir: "/data/servers/3"}, p.err
}

func (p *controlledPanel) Edit(_ context.Context, _ panel.Actor, id int64, e panel.Edit) error {
	p.calls, p.edit = append(p.calls, fmt.Sprintf("edit %d", id)), e
	return p.err
}

func (p *controlledPanel) RetryInstall(_ context.Context, _ panel.Actor, id int64) error {
	p.calls = append(p.calls, fmt.Sprintf("install %d", id))
	return p.err
}

func (p *controlledPanel) Delete(_ context.Context, _ panel.Actor, id int64, confirm string) error {
	p.calls = append(p.calls, fmt.Sprintf("delete %d %s", id, confirm))
	return p.err
}

func (p *controlledPanel) Backups(context.Context, panel.Actor, int64) (nodeapi.Backups, error) {
	p.calls = append(p.calls, "wait")
	return nodeapi.Backups{Last: p.last}, nil
}

// serveControl serves p as the cblstk that runs on the data directory it
// returns.
func serveControl(t *testing.T, p control.Panel) string {
	t.Helper()
	data := t.TempDir()
	ln, err := net.Listen("unix", control.SocketPath(data))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- control.Serve(ctx, ln, p, slog.New(slog.DiscardHandler)) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("control: %v", err)
		}
	})
	return data
}

func TestServerControlCommands(t *testing.T) {
	failed := nodeapi.LastTask{Task: nodeapi.TaskInstall, Failed: true}
	create := []string{"create", "-name", "smp", "-loader", "fabric", "-version", "26.4", "-accept-eula"}
	tests := []struct {
		name       string
		give       []string
		err        error
		last       nodeapi.LastTask
		wantCode   int
		wantCalls  string
		wantCreate panel.CreateServer
		wantEdit   panel.Edit
		wantOut    string
		wantErr    string
	}{
		{
			name: "create", give: create, wantCalls: "create, wait",
			wantCreate: panel.CreateServer{Name: "smp", Loader: loaders.Fabric, Game: "26.4", JavaPath: "java", JavaArgs: []string{}, Port: 25565, MemLimitMB: 4096, AcceptEULA: true},
			wantOut:    "created server 3 \"smp\" in /data/servers/3\ninstalled\n",
		},
		{
			name:      "create with everything",
			give:      append(create, "-mem", "2048", "-port", "25570", "-owner", "bob", "-java", "/opt/java", "-java-args", "-Xss1M  -Dx=y"),
			wantCalls: "create, wait",
			wantCreate: panel.CreateServer{
				Name: "smp", Loader: loaders.Fabric, Game: "26.4", JavaPath: "/opt/java", JavaArgs: []string{"-Xss1M", "-Dx=y"},
				Port: 25570, MemLimitMB: 2048, Owner: "bob", AcceptEULA: true,
			},
			wantOut: "installed",
		},
		{name: "create, unstable", give: append(create, "-accept-unstable"), wantCalls: "create, wait", wantCreate: panel.CreateServer{Name: "smp", Loader: loaders.Fabric, Game: "26.4", JavaPath: "java", JavaArgs: []string{}, Port: 25565, MemLimitMB: 4096, AcceptEULA: true, AcceptUnstable: true}, wantOut: "installed"},
		{name: "create refused", give: create, err: panel.ErrNameTaken, wantCode: exitError, wantCalls: "create",
			wantCreate: panel.CreateServer{Name: "smp", Loader: loaders.Fabric, Game: "26.4", JavaPath: "java", JavaArgs: []string{}, Port: 25565, MemLimitMB: 4096, AcceptEULA: true},
			wantErr:    "cblstk server create: server name already taken"},
		{name: "create, install refused", give: create, err: nodeapi.ErrBusy, wantCode: exitError, wantCalls: "create",
			wantCreate: panel.CreateServer{Name: "smp", Loader: loaders.Fabric, Game: "26.4", JavaPath: "java", JavaArgs: []string{}, Port: 25565, MemLimitMB: 4096, AcceptEULA: true},
			wantOut:    "created server 3", wantErr: "busy"},
		{name: "create, install failed", give: create, last: failed, wantCode: exitError, wantCalls: "create, wait",
			wantCreate: panel.CreateServer{Name: "smp", Loader: loaders.Fabric, Game: "26.4", JavaPath: "java", JavaArgs: []string{}, Port: 25565, MemLimitMB: 4096, AcceptEULA: true},
			wantOut:    "created server 3", wantErr: "install failed"},
		{name: "rename", give: []string{"edit", "-id", "3", "-name", "x"}, wantCalls: "edit 3", wantEdit: panel.Edit{Name: new("x")}, wantOut: "changed server 3\n"},
		{name: "upgrade", give: []string{"edit", "-id", "3", "-version", "26.4"}, wantCalls: "edit 3, wait", wantEdit: panel.Edit{Game: new("26.4")}, wantOut: "changed server 3\ninstalled\n"},
		{name: "upgrade, unstable", give: []string{"edit", "-id", "3", "-version", "26.4", "-accept-unstable"}, wantCalls: "edit 3, wait", wantEdit: panel.Edit{Game: new("26.4"), AcceptUnstable: true}, wantOut: "installed"},
		{
			name:      "edit the machine's values",
			give:      []string{"edit", "-id", "3", "-mem", "1024", "-port", "1", "-java", "j", "-java-args", ""},
			wantCalls: "edit 3", wantEdit: panel.Edit{MemLimitMB: new(1024), Port: new(1), JavaPath: new("j"), JavaArgs: &[]string{}}, wantOut: "changed",
		},
		{name: "edit refused", give: []string{"edit", "-id", "3", "-mem", "1024"}, err: panel.ErrNotStopped, wantCode: exitError, wantCalls: "edit 3",
			wantEdit: panel.Edit{MemLimitMB: new(1024)}, wantErr: "cblstk server edit: the server must be stopped first"},
		{name: "install", give: []string{"install", "-id", "3"}, wantCalls: "install 3, wait", wantOut: "installed\n"},
		{name: "install refused", give: []string{"install", "-id", "3"}, err: panel.ErrOwnJar, wantCode: exitError, wantCalls: "install 3", wantErr: "jar of its own"},
		{name: "install failed", give: []string{"install", "-id", "3"}, last: failed, wantCode: exitError, wantCalls: "install 3, wait", wantErr: "install failed"},
		{name: "delete", give: []string{"delete", "-id", "3", "-confirm", "smp"}, wantCalls: "delete 3 smp", wantOut: "deleted server 3\n"},
		{name: "delete refused", give: []string{"delete", "-id", "3"}, err: panel.ErrNotConfirmed, wantCode: exitError, wantCalls: "delete 3 ", wantErr: "type the server's name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &controlledPanel{err: tt.err, last: tt.last}
			data := serveControl(t, p)
			code, stdout, stderr := runCLI(t, append(append([]string{"server"}, tt.give...), "-data", data)...)
			if code != tt.wantCode {
				t.Errorf("exit %d, want %d", code, tt.wantCode)
			}
			if got := strings.Join(p.calls, ", "); got != tt.wantCalls {
				t.Errorf("cblstk was asked %q, want %q", got, tt.wantCalls)
			}
			if !reflect.DeepEqual(p.created, tt.wantCreate) || !reflect.DeepEqual(p.edit, tt.wantEdit) {
				t.Errorf("asked to create %+v and edit %+v; want %+v and %+v", p.created, p.edit, tt.wantCreate, tt.wantEdit)
			}
			checkOutput(t, "stdout", stdout, tt.wantOut)
			checkOutput(t, "stderr", stderr, tt.wantErr)
		})
	}
}

func TestServerControlErrors(t *testing.T) {
	data := t.TempDir()
	tests := []struct {
		name     string
		give     []string
		wantCode int
		wantErr  string
	}{
		{name: "create while nothing runs", give: []string{"create", "-name", "x", "-loader", "vanilla", "-version", "26.4", "-accept-eula"}, wantCode: exitError, wantErr: "isn't running"},
		{name: "edit while nothing runs", give: []string{"edit", "-id", "1", "-name", "x"}, wantCode: exitError, wantErr: "isn't running"},
		{name: "install while nothing runs", give: []string{"install", "-id", "1"}, wantCode: exitError, wantErr: "isn't running"},
		{name: "delete while nothing runs", give: []string{"delete", "-id", "1", "-confirm", "x"}, wantCode: exitError, wantErr: "isn't running"},
		{name: "create without the EULA", give: []string{"create", "-name", "x", "-loader", "vanilla", "-version", "26.4"}, wantCode: exitUsage, wantErr: "-accept-eula"},
		{name: "create with an unknown loader", give: []string{"create", "-name", "x", "-loader", "quilt", "-version", "26.4", "-accept-eula"}, wantCode: exitUsage, wantErr: "vanilla, fabric, paper, forge or neoforge"},
		{name: "versions of an unknown loader", give: []string{"versions", "-loader", "quilt"}, wantCode: exitUsage, wantErr: "vanilla, fabric, paper, forge or neoforge"},
		{name: "edit nothing", give: []string{"edit", "-id", "1"}, wantCode: exitUsage, wantErr: "nothing to change"},
		{name: "edit nothing, unstable", give: []string{"edit", "-id", "1", "-accept-unstable"}, wantCode: exitUsage, wantErr: "nothing to change"},
		{name: "edit no server", give: []string{"edit", "-name", "x"}, wantCode: exitUsage, wantErr: "-id"},
		{name: "install no server", give: []string{"install"}, wantCode: exitUsage, wantErr: "-id"},
		{name: "delete no server", give: []string{"delete", "-confirm", "x"}, wantCode: exitUsage, wantErr: "-id"},
		{name: "stray arguments", give: []string{"delete", "3"}, wantCode: exitUsage, wantErr: "takes no arguments"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"server"}, tt.give...)
			if tt.give[0] != "versions" && tt.name != "stray arguments" {
				args = append(args, "-data", data)
			}
			code, stdout, stderr := runCLI(t, args...)
			if code != tt.wantCode || stdout != "" {
				t.Errorf("exit %d, stdout %q; want %d and none", code, stdout, tt.wantCode)
			}
			checkOutput(t, "stderr", stderr, tt.wantErr)
		})
	}
}

func TestServerVersions(t *testing.T) {
	up := true
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !up {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"versions":[{"id":"26.4","type":"release","releaseTime":"2026-12-15T10:00:00Z"},{"id":"26.3","type":"release","releaseTime":"2026-09-15T10:00:00Z"}]}`)
	}))
	defer source.Close()
	real := newLoaders
	defer func() { newLoaders = real }()
	newLoaders = func() *loaders.Client {
		c := loaders.NewClient()
		c.Mojang = source.URL
		return c
	}
	if code, stdout, stderr := runCLI(t, "server", "versions", "-loader", "vanilla"); code != exitOK || stdout != "26.4\n26.3\n" {
		t.Errorf("versions: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	up = false
	if code, stdout, stderr := runCLI(t, "server", "versions", "-loader", "vanilla"); code != exitError || stdout != "" || !strings.Contains(stderr, "503") {
		t.Errorf("versions, source down: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// TestServerEditHelp checks that edit promises no defaults: what is not given
// stays as it is.
func TestServerEditHelp(t *testing.T) {
	code, _, stderr := runCLI(t, "server", "edit", "-h")
	if code != exitOK || !strings.Contains(stderr, "-mem") || strings.Count(stderr, "(default") != 1 {
		t.Errorf("edit -h: exit %d, %s; want one default, -data's", code, stderr)
	}
}
