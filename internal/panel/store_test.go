package panel

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/db"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

const serversDir = "/data/servers"

func newStore(t *testing.T) *Store {
	t.Helper()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "cblstk.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return NewStore(database)
}

func validServer() NewServer {
	return NewServer{
		Name: "demo", Dir: serversDir + "/demo", Jar: "server.jar", JavaPath: "java",
		Port: 25565, MemLimitMB: 2048,
	}
}

func TestStoreAdd(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	ns := validServer()
	ns.Dir = serversDir + "/demo/./world/.."
	ns.JavaArgs = []string{"-Dmotd=hello world"} // one argument, with a space
	got, err := st.Add(ctx, serversDir, ns)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	want := Server{
		ID: got.ID, Name: "demo", Dir: serversDir + "/demo", Jar: "server.jar", JavaPath: "java",
		JavaArgs: []string{"-Dmotd=hello world"}, Port: 25565, MemLimitMB: 2048,
		State: nodeapi.StateStopped, Settings: ServerSettings{BackupKeep: 7}, Offsite: true,
	}
	if got.ID == 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("Add = %+v, want %+v", got, want)
	}

	plain := validServer()
	plain.Name, plain.Dir, plain.Port = "plain", serversDir+"/plain", 25566
	got, err = st.Add(ctx, serversDir, plain)
	if err != nil || got.JavaArgs != nil {
		t.Errorf("Add without java args = %+v, %v; want no args", got, err)
	}
	var stored string
	if err := st.db.QueryRowContext(ctx, `SELECT group_concat(java_args, '|') FROM (SELECT java_args FROM servers ORDER BY id)`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if want := `["-Dmotd=hello world"]|`; stored != want {
		t.Errorf("stored java_args = %q, want %q (JSON, empty when none)", stored, want)
	}

	if _, err := st.Add(ctx, serversDir, validServer()); !errors.Is(err, ErrNameTaken) {
		t.Errorf("Add with a taken name: %v, want ErrNameTaken", err)
	}
	list, err := st.Servers(ctx)
	if err != nil || len(list) != 2 {
		t.Errorf("Servers after adds = %d servers, %v; want 2", len(list), err)
	}
}

func TestStoreAddValidates(t *testing.T) {
	tests := []struct {
		name    string
		change  func(*NewServer)
		wantErr string // "" means valid
	}{
		{name: "valid", change: func(*NewServer) {}},
		{name: "name with digits and dashes", change: func(ns *NewServer) { ns.Name = "smp-2026" }},
		{name: "name of 32", change: func(ns *NewServer) { ns.Name = strings.Repeat("a", 32) }},
		{name: "name of 33", change: func(ns *NewServer) { ns.Name = strings.Repeat("a", 33) }, wantErr: "name"},
		{name: "empty name", change: func(ns *NewServer) { ns.Name = "" }, wantErr: "name"},
		{name: "upper case name", change: func(ns *NewServer) { ns.Name = "Demo" }, wantErr: "name"},
		{name: "name with a slash", change: func(ns *NewServer) { ns.Name = "a/b" }, wantErr: "name"},
		{name: "dir is the servers dir", change: func(ns *NewServer) { ns.Dir = serversDir }, wantErr: "dir"},
		{name: "dir outside", change: func(ns *NewServer) { ns.Dir = "/data/other" }, wantErr: "dir"},
		{name: "dir sharing a prefix", change: func(ns *NewServer) { ns.Dir = serversDir + "-evil/x" }, wantErr: "dir"},
		{name: "dir escaping with dot-dot", change: func(ns *NewServer) { ns.Dir = serversDir + "/../x" }, wantErr: "dir"},
		{name: "relative dir", change: func(ns *NewServer) { ns.Dir = "servers/demo" }, wantErr: "dir"},
		{name: "deep dir", change: func(ns *NewServer) { ns.Dir = serversDir + "/team/demo" }},
		{name: "jar path", change: func(ns *NewServer) { ns.Jar = "lib/server.jar" }, wantErr: "jar"},
		{name: "empty jar", change: func(ns *NewServer) { ns.Jar = "" }, wantErr: "jar"},
		{name: "jar dot", change: func(ns *NewServer) { ns.Jar = "." }, wantErr: "jar"},
		{name: "jar dot-dot", change: func(ns *NewServer) { ns.Jar = ".." }, wantErr: "jar"},
		{name: "empty java", change: func(ns *NewServer) { ns.JavaPath = "" }, wantErr: "java path"},
		{name: "empty java arg", change: func(ns *NewServer) { ns.JavaArgs = []string{"-Xss1M", ""} }, wantErr: "java args"},
		{name: "port 0", change: func(ns *NewServer) { ns.Port = 0 }, wantErr: "port"},
		{name: "port 1", change: func(ns *NewServer) { ns.Port = 1 }},
		{name: "port 65535", change: func(ns *NewServer) { ns.Port = 65535 }},
		{name: "port 65536", change: func(ns *NewServer) { ns.Port = 65536 }, wantErr: "port"},
		{name: "memory 511", change: func(ns *NewServer) { ns.MemLimitMB = 511 }, wantErr: "memory"},
		{name: "memory 512", change: func(ns *NewServer) { ns.MemLimitMB = 512 }},
		{name: "memory 65536", change: func(ns *NewServer) { ns.MemLimitMB = 65536 }},
		{name: "memory 65537", change: func(ns *NewServer) { ns.MemLimitMB = 65537 }, wantErr: "memory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := newStore(t)
			ns := validServer()
			tt.change(&ns)
			_, err := st.Add(context.Background(), serversDir, ns)
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("Add: %v, want it valid", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidServer) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Add: %v, want ErrInvalidServer about %s", err, tt.wantErr)
			}
			if list, _ := st.Servers(context.Background()); len(list) != 0 {
				t.Error("an invalid server was stored")
			}
		})
	}
}

func TestStoreAddReportsEveryProblem(t *testing.T) {
	st := newStore(t)
	_, err := st.Add(context.Background(), serversDir, NewServer{Name: "Bad!", Dir: "/", Jar: "a/b"})
	for _, field := range []string{"name", "dir", "jar", "java path", "port", "memory"} {
		if err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("error %v does not mention %s", err, field)
		}
	}
}

func TestStoreAddRefusesWhatAnotherServerHas(t *testing.T) {
	tests := []struct {
		name     string
		giveName string
		giveDir  string
		givePort int
		wantErr  error // nil means it is added
	}{
		{name: "all its own", giveName: "b", giveDir: "/team/b", givePort: 25566},
		{name: "a directory that shares a prefix", giveName: "b", giveDir: "/team/demo-2", givePort: 25566},
		{name: "the name", giveName: "demo", giveDir: "/team/b", givePort: 25566, wantErr: ErrNameTaken},
		{name: "the port", giveName: "b", giveDir: "/team/b", givePort: 25565, wantErr: ErrPortTaken},
		{name: "the directory", giveName: "b", giveDir: "/team/demo", givePort: 25566, wantErr: ErrDirTaken},
		{name: "the directory, spelled another way", giveName: "b", giveDir: "/team/./x/../demo/", givePort: 25566, wantErr: ErrDirTaken},
		{name: "a directory inside it", giveName: "b", giveDir: "/team/demo/world", givePort: 25566, wantErr: ErrDirTaken},
		{name: "the directory it is in", giveName: "b", giveDir: "/team", givePort: 25566, wantErr: ErrDirTaken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := newStore(t)
			first := validServer()
			first.Dir = serversDir + "/team/demo"
			if _, err := st.Add(t.Context(), serversDir, first); err != nil {
				t.Fatal(err)
			}
			ns := validServer()
			ns.Name, ns.Dir, ns.Port = tt.giveName, serversDir+tt.giveDir, tt.givePort
			_, err := st.Add(t.Context(), serversDir, ns)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("Add: %v, want %v", err, tt.wantErr)
			}
			want := 2
			if tt.wantErr != nil {
				want = 1
			}
			if list, err := st.Servers(t.Context()); err != nil || len(list) != want {
				t.Errorf("%d servers stored, %v; want %d", len(list), err, want)
			}
		})
	}
}
