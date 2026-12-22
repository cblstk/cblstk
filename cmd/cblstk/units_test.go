package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUnitsWritesTheFiles(t *testing.T) {
	out := t.TempDir()
	code, stdout, stderr := runCLI(t, "units", "-out", out)
	if code != exitOK {
		t.Fatalf("units: exit %d, stderr %q", code, stderr)
	}
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
		if !strings.Contains(stdout, filepath.Join(out, e.Name())) {
			t.Errorf("stdout %q does not name %s", stdout, e.Name())
		}
	}
	if want := []string{"49-cblstk-limit.rules", "50-cblstk.rules", "cblstk-dbus.conf", "cblstk-files@.service", "cblstk-limit@.service", "cblstk-server@.service", "cblstk.conf", "cblstk.service"}; !slices.Equal(names, want) {
		t.Errorf("files = %q, want %q", names, want)
	}
	unit, err := os.ReadFile(filepath.Join(out, "cblstk-server@.service"))
	if err != nil {
		t.Fatal(err)
	}
	// The defaults are where install.sh puts things.
	if !strings.Contains(string(unit), "\nExecStart=/usr/local/bin/cblstk run-server -id %i\n") {
		t.Errorf("server unit with the defaults:\n%s", unit)
	}
}

func TestUnitsUserMode(t *testing.T) {
	out := t.TempDir()
	code, _, stderr := runCLI(t, "units", "-mode", "user", "-binary", "/home/dev/cblstk", "-data", "/home/dev/data", "-out", out)
	if code != exitOK {
		t.Fatalf("units -mode user: exit %d, stderr %q", code, stderr)
	}
	unit, err := os.ReadFile(filepath.Join(out, "cblstk-server@.service"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(unit), "\nExecStart=/home/dev/cblstk run-server -id %i\n") {
		t.Errorf("user server unit:\n%s", unit)
	}
}

func TestUnitsErrors(t *testing.T) {
	out := t.TempDir()
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
	}{
		{name: "no output directory", args: []string{}, wantCode: exitUsage, wantStderr: "-out"},
		{name: "unknown mode", args: []string{"-mode", "root", "-out", out}, wantCode: exitUsage, wantStderr: `mode "root"`},
		{name: "relative binary", args: []string{"-binary", "cblstk", "-out", out}, wantCode: exitUsage, wantStderr: "binary"},
		{name: "system data outside /var/lib", args: []string{"-data", "/srv/cblstk", "-out", out}, wantCode: exitUsage, wantStderr: "/var/lib"},
		{name: "missing output directory", args: []string{"-out", filepath.Join(out, "missing")}, wantCode: exitError, wantStderr: "missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, stderr := runCLI(t, append([]string{"units"}, tt.args...)...)
			if code != tt.wantCode || !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("exit %d, stderr %q; want %d and %q", code, stderr, tt.wantCode, tt.wantStderr)
			}
		})
	}
}
