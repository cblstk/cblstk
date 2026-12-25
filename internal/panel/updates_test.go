package panel

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// outdated is a server whose mods, data pack and resource pack all have
// something newer, and what Modrinth has.
func outdated(t *testing.T) (*fixture, *site) {
	t.Helper()
	pack := packRelease
	pack.id, pack.day = "rversio2", 2
	return withContent(t, map[string]string{
		"mods/a.jar": "aversio1", "mods/b.jar.disabled": "bversio1", "mods/c.jar": "cversio1", "mods/own.jar": "own",
		"world/datapacks/p.zip": "pversio1", "server.properties": "resource-pack=" + packRelease.url() + "\nrequire-resource-pack=true\n",
	},
		siteVersion{id: "aversio1", project: "aaaaaaaa", day: 1}, siteVersion{id: "aversio2", project: "aaaaaaaa", day: 2, needs: "eeeeeeee"},
		siteVersion{id: "bversio1", project: "bbbbbbbb", day: 1}, siteVersion{id: "bversio2", project: "bbbbbbbb", day: 2},
		siteVersion{id: "cversio1", project: "cccccccc", day: 1}, siteVersion{id: "eversio1", project: "eeeeeeee", day: 1},
		siteVersion{id: "pversio1", project: "pppppppp", day: 1, loader: "datapack", file: "p.zip"},
		siteVersion{id: "pversio2", project: "pppppppp", day: 2, loader: "datapack", file: "p-2.zip"},
		packRelease, pack,
	)
}

func changeLines(list []Change) []string {
	var lines []string
	for _, c := range list {
		lines = append(lines, fmt.Sprintf("%s %s %s: %s to %s", c.Kind, c.Project.Title, c.File, c.From.ID, c.To.ID))
	}
	return lines
}

func TestUpdates(t *testing.T) {
	f, s := outdated(t)
	got, err := f.svc.Updates(t.Context(), accessActors["owner"], 1)
	want := []string{
		"mod AAAAAAAA a.jar: aversio1 to aversio2", "mod EEEEEEEE :  to eversio1", // A needs it now
		"mod BBBBBBBB b.jar.disabled: bversio1 to bversio2", "datapack PPPPPPPP p.zip: pversio1 to pversio2",
		"resourcepack RRRRRRRR : rversio1 to rversio2",
	}
	if err != nil || !slices.Equal(changeLines(got), want) {
		t.Errorf("Updates =\n%s, %v\nwant\n%s", strings.Join(changeLines(got), "\n"), err, strings.Join(want, "\n"))
	}
	if len(f.node.installs) != 0 || scalar(t, f.db, auditRows) != "" {
		t.Error("looking changed something")
	}
	s.down = true
	if _, err := f.svc.Updates(t.Context(), CLI, 1); !errors.Is(err, ErrModrinth) {
		t.Errorf("with Modrinth down: %v, want ErrModrinth", err)
	}
}

func TestUpdateEverything(t *testing.T) {
	f, _ := outdated(t)
	ctx, owner := t.Context(), accessActors["owner"]
	if err := f.svc.UpdateEverything(ctx, owner, 1); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"mods/aaaaaaaa-2.jar <- mods/a.jar", "mods/eeeeeeee-1.jar", "mods/bbbbbbbb-2.jar.disabled <- mods/b.jar.disabled",
		"world/datapacks/p-2.zip <- world/datapacks/p.zip",
	}
	if got := f.installs(t); !slices.Equal(got, want) {
		t.Errorf("installed %q, want %q", got, want)
	}
	if n := countTasks(f, "content "); n != 1 {
		t.Errorf("%d tasks for the files, want all in one", n)
	}
	if lines := f.packLines(); !strings.Contains(lines, "versions/rversio2/") || !strings.Contains(lines, "require-resource-pack=true") || !strings.Contains(lines, "5a1rversio2") {
		t.Errorf("the properties have\n%s\nwant the newer pack, still required", lines)
	}
	if got := scalar(t, f.db, auditRows); !strings.Contains(got, "2|resource_pack|") || !strings.Contains(got, "2|content_install|mods/aaaaaaaa-2.jar over mods/a.jar") {
		t.Errorf("audit rows = %q, want the files and the pack", got)
	}
}

func countTasks(f *fixture, prefix string) int {
	n := 0
	for _, task := range f.node.tasks {
		if strings.HasPrefix(task, prefix) {
			n++
		}
	}
	return n
}

// Only files need the server stopped: a resource pack is a setting.
func TestUpdateEverythingWhileItRuns(t *testing.T) {
	f, _ := outdated(t)
	f.node.live = []nodeapi.Status{{ServerID: 1, State: nodeapi.StateRunning}}
	before := f.packLines()
	if err := f.svc.UpdateEverything(t.Context(), CLI, 1); !errors.Is(err, nodeapi.ErrRunning) {
		t.Errorf("UpdateEverything: %v, want ErrRunning", err)
	}
	if f.packLines() != before || len(f.node.installs) != 0 {
		t.Error("half of it was done")
	}
	for name := range f.node.files {
		if name != "server.properties" {
			delete(f.node.files, name)
		}
	}
	if err := f.svc.UpdateEverything(t.Context(), CLI, 1); err != nil || !strings.Contains(f.packLines(), "rversio2") || len(f.node.installs) != 0 {
		t.Errorf("only the resource pack: %v, %q; want it changed", err, f.packLines())
	}
}

func TestUpdateEverythingWithNothingToUpdate(t *testing.T) {
	for name, properties := range map[string]string{
		"no resource pack": "", "a pack from elsewhere": "resource-pack=https\\://example.com/p.zip\n", "the newest pack": "resource-pack=" + packRelease.url() + "\n",
		"a pack nobody has": "resource-pack=https\\://cdn.modrinth.com/data/rrrrrrrr/versions/gonegone/p.zip\n",
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := withContent(t, map[string]string{"mods/c.jar": "cversio1", "server.properties": properties},
				siteVersion{id: "cversio1", project: "cccccccc", day: 1}, packRelease)
			if got, err := f.svc.Updates(t.Context(), CLI, 1); err != nil || len(got) != 0 {
				t.Errorf("Updates = %q, %v; want none", changeLines(got), err)
			}
			if err := f.svc.UpdateEverything(t.Context(), CLI, 1); !errors.Is(err, ErrInstalled) {
				t.Errorf("UpdateEverything: %v, want ErrInstalled", err)
			}
		})
	}
}

// A pack that was for the Minecraft version before an upgrade is replaced by
// one for the server's own.
func TestUpdatesOfAResourcePackForAnotherVersion(t *testing.T) {
	old, now := packRelease, packRelease
	old.games = "26.2"
	now.id, now.day, now.channel = "rversio2", 2, "beta"
	f, s := withContent(t, map[string]string{"server.properties": "resource-pack=" + packRelease.url() + "\n"}, old, now)
	if got, err := f.svc.Updates(t.Context(), CLI, 1); err != nil || len(got) != 0 {
		t.Errorf("Updates = %q, %v; want none: a release does not move on to a beta", changeLines(got), err)
	}
	s.releases[1].channel = "release"
	if got, err := f.svc.Updates(t.Context(), CLI, 1); err != nil || len(got) != 1 || got[0].To.ID != "rversio2" || got[0].Kind != modrinth.ResourcePack {
		t.Errorf("Updates = %q, %v; want the pack", changeLines(got), err)
	}
}

func TestUpdatesAreForOwners(t *testing.T) {
	f, _ := outdated(t)
	for name, call := range map[string]func(Actor, int64) error{
		"Updates":          func(by Actor, id int64) error { _, err := f.svc.Updates(t.Context(), by, id); return err },
		"UpdateEverything": func(by Actor, id int64) error { return f.svc.UpdateEverything(t.Context(), by, id) },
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
}
