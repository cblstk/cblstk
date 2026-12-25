package nodeapi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestParseFilePath(t *testing.T) {
	tests := []struct {
		give     string
		wantName string
		wantDir  string
	}{
		{give: "", wantName: "", wantDir: ""},
		{give: "server.properties", wantName: "server.properties", wantDir: ""},
		{give: "world/datapacks/a b.zip", wantName: "a b.zip", wantDir: "world/datapacks"},
		{give: "..hidden/...", wantName: "...", wantDir: "..hidden"},
		{give: "mods/süß.jar", wantName: "süß.jar", wantDir: "mods"},
		{give: strings.Repeat("a", 240), wantName: strings.Repeat("a", 240), wantDir: ""},
		{give: strings.Repeat("a/", 511) + "bb", wantName: "bb", wantDir: strings.TrimSuffix(strings.Repeat("a/", 511), "/")}, // the longest
	}
	for _, tt := range tests {
		t.Run(tt.give, func(t *testing.T) {
			p, err := ParseFilePath(tt.give)
			if err != nil {
				t.Fatalf("ParseFilePath: %v", err)
			}
			if p.String() != tt.give || p.Name() != tt.wantName || p.Dir().String() != tt.wantDir {
				t.Errorf("ParseFilePath = %q, named %q in %q; want %q in %q", p, p.Name(), p.Dir(), tt.wantName, tt.wantDir)
			}
			if p.IsRoot() != (tt.give == "") {
				t.Errorf("IsRoot = %t for %q", p.IsRoot(), tt.give)
			}
		})
	}
}

func TestParseFilePathRefuses(t *testing.T) {
	for _, give := range []string{
		".",
		"..",
		"/etc/passwd",
		"../other",
		"world/../../other",
		"world/..",
		"world/",
		"world//level.dat",
		"./world",
		"a\x00b",
		"a\nb",
		"a\x7fb",
		"a\u0085b",
		"a\xffb", // not UTF-8
		strings.Repeat("a", 241),
		strings.Repeat("a/", 600) + "a",
	} {
		t.Run(give, func(t *testing.T) {
			if p, err := ParseFilePath(give); !errors.Is(err, ErrInvalidFilePath) || !p.IsRoot() {
				t.Errorf("ParseFilePath(%q) = %q, %v; want ErrInvalidFilePath", give, p, err)
			}
		})
	}
}

func TestFilePathJoin(t *testing.T) {
	mods, err := ParseFilePath("mods")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		dir     FilePath
		give    string
		want    string
		wantErr bool
	}{
		{name: "in a folder", dir: mods, give: "a.jar", want: "mods/a.jar"},
		{name: "in the server's folder", give: "a.jar", want: "a.jar"},
		{name: "no name", dir: mods, give: "", wantErr: true},
		{name: "a path", dir: mods, give: "a/b.jar", wantErr: true},
		{name: "a way out", dir: mods, give: "..", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.dir.Join(tt.give)
			if got.String() != tt.want || errors.Is(err, ErrInvalidFilePath) != tt.wantErr {
				t.Errorf("Join(%q) = %q, %v; want %q, an error: %t", tt.give, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

// TestFilePathInJSON is how a path crosses to a files unit: it is checked
// again on the other side.
func TestFilePathInJSON(t *testing.T) {
	p, err := ParseFilePath("mods/süß \"a\".jar")
	if err != nil {
		t.Fatal(err)
	}
	line, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var got FilePath
	if err := json.Unmarshal(line, &got); err != nil || got != p {
		t.Errorf("read back %q, %v; want %q", got, err, p)
	}
	if err := json.Unmarshal([]byte(`"../x"`), &got); !errors.Is(err, ErrInvalidFilePath) {
		t.Errorf("a path out of the folder: %v, want ErrInvalidFilePath", err)
	}
}

func TestSwitchName(t *testing.T) {
	for _, tt := range []struct {
		give, on, off string
		isOff         bool
	}{
		{give: "a.jar", on: "a.jar", off: "a.jar.disabled"},
		{give: "a.jar.disabled", on: "a.jar", off: "a.jar.disabled", isOff: true},
		{give: "disabled", on: "disabled", off: "disabled.disabled"},
	} {
		if on, off, isOff := SwitchName(tt.give, false), SwitchName(tt.give, true), SwitchedOff(tt.give); on != tt.on || off != tt.off || isOff != tt.isOff {
			t.Errorf("%q: on %q, off %q, is off %t; want %+v", tt.give, on, off, isOff, tt)
		}
	}
}
