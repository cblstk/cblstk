package loaders

import (
	"errors"
	"testing"
)

func TestPin(t *testing.T) {
	tests := []struct {
		name        string
		giveLoader  Loader
		giveGame    string
		giveBuild   string // as a pack names it
		wantBuild   string // Pinned.Build
		wantURL     string
		wantHash    string
		wantChannel Channel
	}{
		{
			name: "vanilla", giveLoader: Vanilla, giveGame: "26.4.1", wantChannel: Stable,
			wantURL:  "https://piston-data.mojang.com/v1/objects/20079a472e74225dc17f924ae69eb7710b372f58/server.jar",
			wantHash: "sha1:20079a472e74225dc17f924ae69eb7710b372f58",
		},
		{
			// Not the latest stable loader, but the one asked for, with the
			// latest stable installer. Fabric marks only that latest one.
			name: "fabric, an older loader", giveLoader: Fabric, giveGame: "26.4", giveBuild: "0.19.5",
			wantBuild: "0.19.5+2.0.1", wantChannel: Stable,
			wantURL: "https://meta.fabricmc.net/v2/versions/loader/26.4/0.19.5/2.0.1/server/jar",
		},
		{
			name: "fabric, a stable loader", giveLoader: Fabric, giveGame: "26.4", giveBuild: "0.20.1",
			wantBuild: "0.20.1+2.0.1", wantChannel: Stable,
			wantURL: "https://meta.fabricmc.net/v2/versions/loader/26.4/0.20.1/2.0.1/server/jar",
		},
		{
			name: "fabric, a loader newer than the stable one", giveLoader: Fabric, giveGame: "26.4", giveBuild: "0.21.0",
			wantBuild: "0.21.0+2.0.1", wantChannel: Beta,
			wantURL: "https://meta.fabricmc.net/v2/versions/loader/26.4/0.21.0/2.0.1/server/jar",
		},
		{
			// As Pinned.Build says it, with the installer of that time.
			name: "fabric, as it was pinned before", giveLoader: Fabric, giveGame: "26.4", giveBuild: "0.19.5+1.1.2",
			wantBuild: "0.19.5+1.1.2", wantChannel: Stable,
			wantURL: "https://meta.fabricmc.net/v2/versions/loader/26.4/0.19.5/1.1.2/server/jar",
		},
		{
			name: "forge, the recommended build", giveLoader: Forge, giveGame: "26.3", giveBuild: "66.1.13",
			wantBuild: "66.1.13", wantChannel: Stable, wantHash: installerSHA1,
			wantURL: "https://maven.minecraftforge.net/net/minecraftforge/forge/26.3-66.1.13/forge-26.3-66.1.13-installer.jar",
		},
		{
			name: "forge, a build it doesn't recommend", giveLoader: Forge, giveGame: "26.3", giveBuild: "66.1.2",
			wantBuild: "66.1.2", wantChannel: Unrecommended, wantHash: installerSHA1,
			wantURL: "https://maven.minecraftforge.net/net/minecraftforge/forge/26.3-66.1.2/forge-26.3-66.1.2-installer.jar",
		},
		{
			name: "neoforge, an older build", giveLoader: NeoForge, giveGame: "26.3", giveBuild: "26.3.0.118",
			wantBuild: "26.3.0.118", wantChannel: Stable, wantHash: installerSHA1,
			wantURL: "https://maven.neoforged.net/releases/net/neoforged/neoforge/26.3.0.118/neoforge-26.3.0.118-installer.jar",
		},
		{
			name: "neoforge, a beta", giveLoader: NeoForge, giveGame: "26.4.1", giveBuild: "26.4.1.5-beta",
			wantBuild: "26.4.1.5-beta", wantChannel: Beta, wantHash: installerSHA1,
			wantURL: "https://maven.neoforged.net/releases/net/neoforged/neoforge/26.4.1.5-beta/neoforge-26.4.1.5-beta-installer.jar",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, s := newTestClient(t)
			s.set("/forge/net/minecraftforge/forge/26.3-66.1.2/forge-26.3-66.1.2-installer.jar.sha1", "473876c63f20d393713af37090362e9f3a438e2b")
			s.set("/neoforge/net/neoforged/neoforge/26.3.0.118/neoforge-26.3.0.118-installer.jar.sha1", "473876c63f20d393713af37090362e9f3a438e2b")
			got, err := c.Pin(t.Context(), tt.giveLoader, tt.giveGame, tt.giveBuild)
			if err != nil {
				t.Fatalf("Pin: %v", err)
			}
			if want := (Pinned{Loader: tt.giveLoader, Game: tt.giveGame, Build: tt.wantBuild}); got.Pinned != want {
				t.Errorf("pinned %+v, want %+v", got.Pinned, want)
			}
			jar, _ := got.Pinned.Files()
			if d := got.Download; d.URL() != tt.wantURL || d.File() != jar || d.Hash() != tt.wantHash {
				t.Errorf("download = %s as %s, hash %q; want %s as %s, hash %q", d.URL(), d.File(), d.Hash(), tt.wantURL, jar, tt.wantHash)
			}
			if again, err := c.Pin(t.Context(), tt.giveLoader, tt.giveGame, got.Pinned.Build); err != nil || again != got {
				t.Errorf("Pin of what it pinned = %+v, %v; want %+v", again, err, got)
			}
			if got.Channel != tt.wantChannel {
				t.Errorf("channel %q, want %q", got.Channel, tt.wantChannel)
			}
		})
	}
}

// TestPinOldFabric: the first loaders have a + in their own version.
func TestPinOldFabric(t *testing.T) {
	c, s := newTestClient(t)
	s.set("/fabric/v2/versions/loader", `[{"version": "0.20.1", "stable": true}, {"version": "0.4.8+build.157", "stable": false}]`)
	for _, id := range []string{"0.4.8+build.157", "0.4.8+build.157+2.0.1"} {
		if got, err := c.Pin(t.Context(), Fabric, "26.4", id); err != nil || got.Pinned.Build != "0.4.8+build.157+2.0.1" {
			t.Errorf("Pin of %s = %q, %v", id, got.Pinned.Build, err)
		}
	}
}

func TestPinRefuses(t *testing.T) {
	tests := []struct {
		name       string
		giveLoader Loader
		giveGame   string
		giveBuild  string
	}{
		{name: "vanilla with a build", giveLoader: Vanilla, giveGame: "26.4.1", giveBuild: "1"},
		{name: "a fabric loader it doesn't list", giveLoader: Fabric, giveGame: "26.4", giveBuild: "0.9.9"},
		{name: "a fabric installer it doesn't list", giveLoader: Fabric, giveGame: "26.4", giveBuild: "0.20.1+9.9.9"},
		{name: "fabric with half an installer", giveLoader: Fabric, giveGame: "26.4", giveBuild: "0.20.1+"},
		{name: "fabric without a loader", giveLoader: Fabric, giveGame: "26.4"},
		{name: "fabric for a version it doesn't have", giveLoader: Fabric, giveGame: "1.13.2", giveBuild: "0.20.1"},
		{name: "a forge build the maven doesn't have", giveLoader: Forge, giveGame: "26.3", giveBuild: "66.1.99"},
		{name: "a forge build that isn't one", giveLoader: Forge, giveGame: "26.3", giveBuild: "../../66.1.13"},
		{name: "a neoforge build for another version", giveLoader: NeoForge, giveGame: "26.3", giveBuild: "21.1.268"},
		{name: "a neoforge build the maven doesn't have", giveLoader: NeoForge, giveGame: "26.3", giveBuild: "26.3.0.200"},
		{name: "paper, which packs don't name", giveLoader: Paper, giveGame: "26.2", giveBuild: "135"},
		{name: "an unknown loader", giveLoader: "quilt", giveGame: "26.4", giveBuild: "0.29.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newTestClient(t)
			got, err := c.Pin(t.Context(), tt.giveLoader, tt.giveGame, tt.giveBuild)
			if err == nil {
				t.Fatalf("Pin = %+v; want an error", got)
			}
			if tt.giveLoader != "quilt" && !errors.Is(err, ErrNoBuild) {
				t.Errorf("Pin: %v; want ErrNoBuild", err)
			}
		})
	}
}
