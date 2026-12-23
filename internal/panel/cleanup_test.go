package panel

import (
	"errors"
	"slices"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

func TestLeftovers(t *testing.T) {
	current := "fabric-server-26.3-7.jar"
	old := "fabric-server-26.2-6.jar"
	tests := []struct {
		name  string
		files map[string]string
		own   bool // the server has a jar of its own
		want  []string
	}{
		{name: "after an upgrade", files: map[string]string{current: "", old: "", "libraries/": "", "versions/": "", "world/": "", "my.jar": ""}, want: []string{"libraries", "versions", old}},
		{name: "no libraries", files: map[string]string{old: "", "libraries": "a file"}, want: []string{old}},
		{name: "never upgraded", files: map[string]string{current: "", "libraries/": ""}},
		{name: "a jar of its own", own: true, files: map[string]string{old: "", "libraries/": ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := withFiles(t, tt.files)
			id := int64(1)
			if tt.own {
				id = 2
			}
			ctx := t.Context()
			srv, err := f.svc.Server(ctx, CLI, id)
			if err != nil {
				t.Fatal(err)
			}
			if !tt.own && srv.Jar != current {
				t.Fatalf("the fixture's jar is %s", srv.Jar)
			}
			l, err := f.svc.Files(ctx, CLI, id, nodeapi.FilePath{})
			if err != nil {
				t.Fatal(err)
			}
			if got := Leftovers(srv, l); !slices.Equal(got, tt.want) {
				t.Errorf("Leftovers = %q, want %q", got, tt.want)
			}
			f.node.tasks = nil

			if err := f.svc.CleanUp(ctx, CLI, id); err != nil {
				t.Fatalf("CleanUp: %v", err)
			}

			var want []string
			if !tt.own {
				want = append(want, "list 1 ")
			}
			for _, name := range tt.want {
				want = append(want, "remove 1 "+name)
			}
			if !slices.Equal(f.node.tasks, want) {
				t.Errorf("node calls = %q, want %q", f.node.tasks, want)
			}
		})
	}
}

func TestCleanUpStopsAtAFailure(t *testing.T) {
	f := withFiles(t, map[string]string{"fabric-server-26.2-6.jar": ""})
	f.node.removeErr = nodeapi.ErrRunning
	if err := f.svc.CleanUp(t.Context(), accessActors["owner"], 1); !errors.Is(err, nodeapi.ErrRunning) {
		t.Errorf("CleanUp: %v, want ErrRunning", err)
	}
	if got := scalar(t, f.db, auditRows); got != "" {
		t.Errorf("audit rows = %q, want none", got)
	}
}
