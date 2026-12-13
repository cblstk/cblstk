package systemd

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

func writeSpecFile(t *testing.T, dir string, id int, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, specName(int64(id))), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadSpec(t *testing.T) {
	specs := t.TempDir()
	writeSpecFile(t, specs, 7, `{"template": "/var/lib/cblstk/servers/smp", "java_path": "/usr/bin/java",
		"java_args": ["-XX:+UseG1GC"], "jar": "server.jar", "mem_limit_mb": 2048}`)

	got, err := ReadSpec(specs, 7)
	if err != nil {
		t.Fatalf("ReadSpec: %v", err)
	}
	want := runner.Spec{ID: 7, Dir: "/var/lib/cblstk/servers/smp", JavaPath: "/usr/bin/java",
		JavaArgs: []string{"-XX:+UseG1GC"}, Jar: "server.jar", MemLimitMB: 2048}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ReadSpec = %+v, want %+v", got, want)
	}
}

func TestReadSpecRefusesBadFiles(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string // in the error
	}{
		{name: "not JSON", content: "template=/srv", want: "invalid character"},
		{name: "unknown field", content: `{"template": "/srv", "user": "root"}`, want: "unknown field"},
		{name: "trailing data", content: `{"template": "/srv"} {"jar": "x.jar"}`, want: "after the spec"},
		{name: "too large", content: `{"java_args": ["` + strings.Repeat("a", maxSpecSize) + `"]}`, want: "larger than"},
		{name: "empty", content: "", want: "EOF"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			specs := t.TempDir()
			writeSpecFile(t, specs, 1, tt.content)
			if _, err := ReadSpec(specs, 1); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("ReadSpec = %v, want an error with %q", err, tt.want)
			}
		})
	}
}

func TestReadSpecMissing(t *testing.T) {
	if _, err := ReadSpec(t.TempDir(), 1); err == nil {
		t.Error("ReadSpec of a missing file: no error")
	}
}
