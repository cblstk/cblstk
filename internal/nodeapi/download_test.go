package nodeapi

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

const (
	testSHA1   = "sha1:20079a472e74225dc17f924ae69eb7710b372f58"
	testSHA256 = "sha256:78efd34434bddbce82c796b2a5829ecebe1a7ef96260ecb66d380e0da5c69ddd"
	testURL    = "https://piston-data.mojang.com/v1/objects/2007/server.jar"
)

func TestParseDownload(t *testing.T) {
	tests := []struct {
		name     string
		giveURL  string
		giveFile string
		giveHash string
		wantErr  bool
	}{
		{name: "mojang with sha1", giveURL: testURL, giveFile: "minecraft-server-26.4.jar", giveHash: testSHA1},
		{name: "paper with sha256", giveURL: "https://fill-data.papermc.io/v1/objects/78/paper-26.4-71.jar", giveFile: "paper-26.4-71.jar", giveHash: testSHA256},
		{name: "fabric without a hash", giveURL: "https://meta.fabricmc.net/v2/versions/loader/26.4/0.20.1/2.0.1/server/jar", giveFile: "f.jar"},
		{name: "forge", giveURL: "https://maven.minecraftforge.net/x-installer.jar", giveFile: "f.jar", giveHash: testSHA1},
		{name: "neoforge", giveURL: "https://maven.neoforged.net/x-installer.jar", giveFile: "f.jar", giveHash: testSHA1},
		{name: "plain http", giveURL: "http://piston-data.mojang.com/server.jar", giveFile: "f.jar", wantErr: true},
		{name: "another host", giveURL: "https://example.com/server.jar", giveFile: "f.jar", wantErr: true},
		{name: "a host that ends like one", giveURL: "https://evil-maven.neoforged.net.example.com/x.jar", giveFile: "f.jar", wantErr: true},
		{name: "a host as the user", giveURL: "https://piston-data.mojang.com@example.com/x.jar", giveFile: "f.jar", wantErr: true},
		{name: "a user", giveURL: "https://me:pw@piston-data.mojang.com/x.jar", giveFile: "f.jar", wantErr: true},
		{name: "another port", giveURL: "https://piston-data.mojang.com:8443/x.jar", giveFile: "f.jar", wantErr: true},
		{name: "not a URL", giveURL: "https://piston-data.mojang.com/%zz", giveFile: "f.jar", wantErr: true},
		{name: "no URL", giveURL: "", giveFile: "f.jar", wantErr: true},
		{name: "a path as the file", giveURL: testURL, giveFile: "../f.jar", wantErr: true},
		{name: "a hidden file", giveURL: testURL, giveFile: ".f.jar", wantErr: true},
		{name: "a file that is no jar", giveURL: testURL, giveFile: "eula.txt", wantErr: true},
		{name: "no file", giveURL: testURL, giveFile: "", wantErr: true},
		{name: "a file name of 128", giveURL: testURL, giveFile: strings.Repeat("a", 124) + ".jar"},
		{name: "a file name of 129", giveURL: testURL, giveFile: strings.Repeat("a", 125) + ".jar", wantErr: true},
		{name: "a hash of no kind", giveURL: testURL, giveFile: "f.jar", giveHash: "20079a472e74225dc17f924ae69eb7710b372f58", wantErr: true},
		{name: "an unknown kind of hash", giveURL: testURL, giveFile: "f.jar", giveHash: "md5:20079a472e74225dc17f924ae69eb771", wantErr: true},
		{name: "a short hash", giveURL: testURL, giveFile: "f.jar", giveHash: "sha256:20079a472e74225dc17f924ae69eb7710b372f58", wantErr: true},
		{name: "a hash that is not hex", giveURL: testURL, giveFile: "f.jar", giveHash: "sha1:" + strings.Repeat("z", 40), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := ParseDownload(tt.giveURL, tt.giveFile, tt.giveHash)
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidDownload) || d != (Download{}) {
					t.Errorf("ParseDownload = %+v, %v; want nothing and ErrInvalidDownload", d, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseDownload: %v", err)
			}
			if d.URL() != tt.giveURL || d.File() != tt.giveFile || d.Hash() != tt.giveHash {
				t.Errorf("ParseDownload = %q %q %q, want what it was given", d.URL(), d.File(), d.Hash())
			}
		})
	}
}

// TestDownloadableChecksRedirects is what a node asks before it follows a
// redirect.
func TestDownloadableChecksRedirects(t *testing.T) {
	for give, want := range map[string]bool{
		"https://fill-data.papermc.io/x.jar": true,
		"http://fill-data.papermc.io/x.jar":  false,
		"https://127.0.0.1/x.jar":            false,
	} {
		u, err := url.Parse(give)
		if err != nil {
			t.Fatal(err)
		}
		if got := Downloadable(u); got != want {
			t.Errorf("Downloadable(%s) = %t, want %t", give, got, want)
		}
	}
}

func TestParseContent(t *testing.T) {
	const url = "https://cdn.modrinth.com/data/gvQqBUqZ/versions/8yeb3Imo/lithium-fabric-0.27.1%2Bmc26.4.jar"
	sum := strings.Repeat("0a", 64)
	tests := []struct {
		name, url, file, sum string
		ok                   bool
	}{
		{name: "a mod", url: url, file: "lithium-fabric-0.27.1+mc26.4.jar", sum: sum, ok: true},
		{name: "a pack with spaces", url: url, file: "My pack [26.4].zip", sum: sum, ok: true},
		{name: "plain http", url: "http://cdn.modrinth.com/a.jar", file: "a.jar", sum: sum},
		{name: "another host", url: "https://example.com/a.jar", file: "a.jar", sum: sum},
		{name: "a loader's host", url: "https://meta.fabricmc.net/a.jar", file: "a.jar", sum: sum},
		{name: "a user", url: "https://me@cdn.modrinth.com/a.jar", file: "a.jar", sum: sum},
		{name: "no URL", url: "https://cdn.modrinth.com/%zz", file: "a.jar", sum: sum},
		{name: "a path", url: url, file: "../a.jar", sum: sum},
		{name: "no name", url: url, file: "", sum: sum},
		{name: "a hidden file", url: url, file: ".jar", sum: sum},
		{name: "another kind of file", url: url, file: "a.sh", sum: sum},
		{name: "a line in the name", url: url, file: "a\n.jar", sum: sum},
		{name: "no hash", url: url, file: "a.jar"},
		{name: "a short hash", url: url, file: "a.jar", sum: sum[2:]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseContent(tt.url, tt.file, tt.sum)
			if !tt.ok {
				if !errors.Is(err, ErrInvalidDownload) || got != (Content{}) {
					t.Errorf("ParseContent = %v, %v; want ErrInvalidDownload", got, err)
				}
				return
			}
			if err != nil || got.URL() != tt.url || got.File() != tt.file || got.SHA512() != tt.sum {
				t.Errorf("ParseContent = %v, %v", got, err)
			}
		})
	}
}
