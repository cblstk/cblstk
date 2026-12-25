package panel

import (
	"errors"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

const projR modrinth.ID = "rrrrrrrr"

var packRelease = siteVersion{id: "rversio1", project: "rrrrrrrr", day: 1, loader: "minecraft", file: "My pack.zip", needs: "bbbbbbbb"}

// packLines are the lines about a resource pack in server 1's properties.
func (f *fixture) packLines() string {
	var lines []string
	for line := range strings.Lines(f.node.files["server.properties"]) {
		if strings.Contains(line, "resource-pack") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	return strings.Join(lines, "\n")
}

func TestSetResourcePack(t *testing.T) {
	for name, before := range map[string]map[string]string{
		"on a server that ran":      {"server.properties": "# mine\nmotd=hi\nrequire-resource-pack=true\nresource-pack=\nresource-pack-sha1=\n"},
		"before the first start":    nil,
		"over another pack's lines": {"server.properties": "motd=hi\nresource-pack=http\\://x/y.zip\nresource-pack-sha1=00\n"},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := withContent(t, before, packRelease)
			ctx, owner := t.Context(), accessActors["owner"]
			if err := f.svc.SetResourcePack(ctx, owner, 1, projR, "rversio1", false); err != nil {
				t.Fatal(err)
			}
			lines := f.packLines()
			for _, want := range []string{"resource-pack-sha1=5a1rversio1", "require-resource-pack=false", "cdn.modrinth.com/data/rrrrrrrr/versions/rversio1/"} {
				if !strings.Contains(lines, want) {
					t.Errorf("the properties have\n%s\nwant %q in it", lines, want)
				}
			}
			if before != nil && !strings.Contains(f.node.files["server.properties"], "motd=hi") {
				t.Error("another setting is gone")
			}
			got, err := f.svc.ResourcePack(ctx, owner, 1)
			if err != nil || got.URL != packRelease.url() || got.Project.Title != "RRRRRRRR" || got.Require {
				t.Errorf("ResourcePack = %+v, %v", got, err)
			}
			if len(f.node.installs) != 0 {
				t.Error("the node downloaded a pack that players get from Modrinth")
			}

			if err := f.svc.SetResourcePack(ctx, owner, 1, projR, "rversio1", true); err != nil {
				t.Fatal(err)
			}
			if got, err := f.svc.ResourcePack(ctx, owner, 1); err != nil || !got.Require {
				t.Errorf("once required, ResourcePack = %+v, %v", got, err)
			}
			if err := f.svc.RemoveResourcePack(ctx, owner, 1); err != nil {
				t.Fatal(err)
			}
			if got, err := f.svc.ResourcePack(ctx, owner, 1); err != nil || got != (ResourcePack{}) {
				t.Errorf("once removed, ResourcePack = %+v, %v; want none", got, err)
			}
			want := strings.Join([]string{"2|resource_pack|" + packRelease.url(), "2|resource_pack|" + packRelease.url() + " (required)", "2|resource_pack|none"}, ",")
			if got := scalar(t, f.db, auditRows); got != want {
				t.Errorf("audit rows = %q, want %q", got, want)
			}
		})
	}
}

func TestResourcePackFromElsewhere(t *testing.T) {
	f, s := withContent(t, map[string]string{"server.properties": "resource-pack=https\\://example.com/p.zip\n"})
	got, err := f.svc.ResourcePack(t.Context(), CLI, 1)
	if err != nil || got.URL != "https://example.com/p.zip" || got.Project.ID != "" {
		t.Errorf("ResourcePack = %+v, %v; want only its address", got, err)
	}
	f.node.files["server.properties"] = "resource-pack=" + packRelease.url() + "\n"
	s.down = true
	if got, err := f.svc.ResourcePack(t.Context(), CLI, 1); err != nil || got.URL != packRelease.url() || got.Project.ID != "" {
		t.Errorf("with Modrinth down, ResourcePack = %+v, %v; want only its address", got, err)
	}
}

func TestOfferAResourcePack(t *testing.T) {
	f, _ := withContent(t, nil, packRelease)
	got, err := f.svc.OfferContent(t.Context(), accessActors["owner"], 1, modrinth.ResourcePack, projR, "")
	if err != nil || got.Version.ID != "rversio1" || got.Project.Title != "RRRRRRRR" || len(got.Missing)+len(got.Needs) != 0 {
		t.Errorf("OfferContent = %+v, %v; want the pack alone", got, err)
	}
}

func TestResourcePackIsForOwners(t *testing.T) {
	f, _ := withContent(t, nil, packRelease)
	ctx := t.Context()
	for name, call := range map[string]func(Actor, int64) error{
		"ResourcePack":       func(by Actor, id int64) error { _, err := f.svc.ResourcePack(ctx, by, id); return err },
		"SetResourcePack":    func(by Actor, id int64) error { return f.svc.SetResourcePack(ctx, by, id, projR, "rversio1", false) },
		"RemoveResourcePack": func(by Actor, id int64) error { return f.svc.RemoveResourcePack(ctx, by, id) },
		"CheckUpgrade":       func(by Actor, id int64) error { _, err := f.svc.CheckUpgrade(ctx, by, id, "26.4"); return err },
	} {
		for role, want := range map[string]error{"viewer": ErrForbidden, "operator": ErrForbidden, "stranger": ErrNotFound} {
			if err := call(accessActors[role], 1); !errors.Is(err, want) {
				t.Errorf("%s by a %s: %v, want %v", name, role, err, want)
			}
		}
		if len(f.node.tasks) != 0 {
			t.Fatalf("%s reached the node for someone who may not: %q", name, f.node.tasks)
		}
		if err := call(CLI, 2); !errors.Is(err, ErrOwnJar) {
			t.Errorf("%s with a jar of its own: %v, want ErrOwnJar", name, err)
		}
	}
	if err := f.svc.SetResourcePack(ctx, CLI, 1, projR, "gone0000", false); !errors.Is(err, modrinth.ErrNotFound) {
		t.Errorf("a version that is not there: %v, want ErrNotFound", err)
	}
	if err := f.svc.SetResourcePack(ctx, CLI, 1, projR, "", false); !errors.Is(err, modrinth.ErrNotFound) {
		t.Errorf("no version: %v, want ErrNotFound: nobody was told which it would be", err)
	}
	f.node.taskErr = nodeapi.ErrBusy
	if err := f.svc.SetResourcePack(ctx, CLI, 1, projR, "rversio1", false); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("a busy node: %v, want ErrBusy", err)
	}
}

func TestCheckUpgrade(t *testing.T) {
	f, s := withContent(t, map[string]string{
		"mods/a.jar": "aversio1", "mods/b.jar": "bversio1", "mods/own.jar": "own", "world/datapacks/p.zip": "pversio1",
		"mods/c.jar.disabled": "bversio1", "mods/own2.jar.disabled": "own 2", // off, so they stop no server from starting
	},
		siteVersion{id: "aversio1", project: "aaaaaaaa", day: 1}, siteVersion{id: "aversio2", project: "aaaaaaaa", day: 2, games: "26.4", channel: "beta"},
		siteVersion{id: "bversio1", project: "bbbbbbbb", day: 1},
		siteVersion{id: "pversio1", project: "pppppppp", day: 1, loader: "datapack", file: "p.zip"},
	)
	got, err := f.svc.CheckUpgrade(t.Context(), accessActors["owner"], 1, "26.4")
	if err != nil || strings.Join(got.Misfits, " ") != "BBBBBBBB PPPPPPPP" || strings.Join(got.Unknown, " ") != "own.jar" {
		t.Errorf("CheckUpgrade to 26.4 = %+v, %v; want B and the data pack, and own.jar unknown", got, err)
	}
	if got, err := f.svc.CheckUpgrade(t.Context(), accessActors["owner"], 1, "26.3"); err != nil || len(got.Misfits) != 0 {
		t.Errorf("CheckUpgrade to its own version = %+v, %v; want no misfits", got, err)
	}
	s.down = true
	if _, err := f.svc.CheckUpgrade(t.Context(), CLI, 1, "26.4"); !errors.Is(err, ErrModrinth) {
		t.Errorf("with Modrinth down: %v, want ErrModrinth", err)
	}
}
