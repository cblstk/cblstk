package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSystemctl puts a systemctl first on PATH that logs its arguments and
// exits with status, and returns the log's path.
func fakeSystemctl(t *testing.T, status string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$*\" >> '" + log + "'\necho 'told so' >&2\nexit " + status + "\n"
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestSetLimit(t *testing.T) {
	const set = "set-property --runtime cblstk-server@3.service MemoryMax=1024M MemorySwapMax=0\n"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "system", args: []string{"-mode", "system", "-limit", "3-1024"}, want: set},
		{name: "user", args: []string{"-mode", "user", "-limit", "3-1024"}, want: "--user " + set},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := fakeSystemctl(t, "0")
			if code, _, stderr := runCLI(t, append([]string{"set-limit"}, tt.args...)...); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			if got, err := os.ReadFile(log); err != nil || string(got) != tt.want {
				t.Errorf("systemctl %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestSetLimitErrors(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
		wantCall   bool
	}{
		{name: "nothing", args: nil, wantCode: exitUsage, wantStderr: "mode"},
		{name: "no mode", args: []string{"-limit", "3-1024"}, wantCode: exitUsage, wantStderr: "mode"},
		{name: "no limit", args: []string{"-mode", "system"}, wantCode: exitUsage, wantStderr: "limit"},
		{name: "a limit that is not one", args: []string{"-mode", "system", "-limit", "3-1024 Description=x"}, wantCode: exitUsage, wantStderr: "limit"},
		{name: "more arguments", args: []string{"-mode", "system", "-limit", "3-1024", "4-1024"}, wantCode: exitUsage, wantStderr: "no arguments"},
		{name: "systemctl fails", args: []string{"-mode", "system", "-limit", "3-1024"}, wantCode: exitError, wantStderr: "told so", wantCall: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := fakeSystemctl(t, "1")
			code, _, stderr := runCLI(t, append([]string{"set-limit"}, tt.args...)...)
			if code != tt.wantCode || !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("exit %d, stderr %q; want %d and %q", code, stderr, tt.wantCode, tt.wantStderr)
			}
			if _, err := os.Stat(log); (err == nil) != tt.wantCall {
				t.Errorf("systemctl called: %t, want %t", err == nil, tt.wantCall)
			}
		})
	}
}
