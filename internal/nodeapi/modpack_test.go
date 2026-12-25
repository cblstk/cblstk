package nodeapi

import (
	"errors"
	"strings"
	"testing"
)

func TestParseModpack(t *testing.T) {
	const at = "https://cdn.modrinth.com/data/5FFgwNNP/versions/YQpPe5Iu/a.mrpack"
	hash := strings.Repeat("0a", 64)
	mod, err := ParseContent("https://cdn.modrinth.com/data/a/versions/b/a.jar", "a.jar", hash)
	if err != nil {
		t.Fatal(err)
	}
	mods, err := ParseFilePath("mods")
	if err != nil {
		t.Fatal(err)
	}
	file := FileInstall{Content: mod, Dir: mods}
	tests := []struct {
		name      string
		url, hash string
		files     []FileInstall
		want      error
	}{
		{name: "a pack", url: at, hash: hash, files: []FileInstall{file}},
		{name: "without files", url: at, hash: hash},
		{name: "as many files as allowed", url: at, hash: hash, files: repeat(file, MaxPackFiles)},
		{name: "a file more", url: at, hash: hash, files: repeat(file, MaxPackFiles+1), want: ErrInvalidDownload},
		{name: "another host", url: "https://example.com/a.mrpack", hash: hash, want: ErrInvalidDownload},
		{name: "not https", url: strings.Replace(at, "https", "http", 1), hash: hash, want: ErrInvalidDownload},
		{name: "no URL", url: "https://a b/", hash: hash, want: ErrInvalidDownload},
		{name: "no hash", url: at, want: ErrInvalidDownload},
		{name: "a file that replaces one", url: at, hash: hash, files: []FileInstall{{Content: mod, Dir: mods, Replaces: mods}}, want: ErrInvalidDownload},
		{name: "a file without a name", url: at, hash: hash, files: []FileInstall{{Dir: mods}}, want: ErrInvalidFilePath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseModpack(tt.url, tt.hash, tt.files)
			if !errors.Is(err, tt.want) {
				t.Fatalf("ParseModpack: %v, want %v", err, tt.want)
			}
			if err == nil && (got.URL() != at || got.SHA512() != hash || len(got.Files()) != len(tt.files)) {
				t.Errorf("ParseModpack = %s, %s, %d files", got.URL(), got.SHA512(), len(got.Files()))
			}
			if err != nil && got.URL() != "" {
				t.Errorf("ParseModpack returned %+v with an error", got)
			}
		})
	}
}

func repeat(f FileInstall, n int) []FileInstall {
	list := make([]FileInstall, n)
	for i := range list {
		list[i] = f
	}
	return list
}

func TestPackMark(t *testing.T) {
	for text, want := range map[string]PackMark{
		"": {}, "versionA": {Version: "versionA"}, "versionA versionB": {Version: "versionA", Next: "versionB"}, " versionB": {Next: "versionB"},
	} {
		if got := ParsePackMark(text); got != want || got.String() != text {
			t.Errorf("ParsePackMark(%q) = %+v, which is written %q; want %+v", text, got, got, want)
		}
	}
}
