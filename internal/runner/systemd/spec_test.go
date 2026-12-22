package systemd

import (
	"reflect"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

func TestSpecLine(t *testing.T) {
	spec := runner.Spec{ID: 7, Dir: "/var/lib/cblstk/servers/smp", JavaPath: "/usr/bin/java",
		JavaArgs: []string{"-XX:+UseG1GC", "-Dline=a\nb"}, Jar: "server.jar", ArgsFile: "libraries/x/unix_args.txt", MemLimitMB: 2048, Port: 25570}
	line, err := encodeSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(line), "\n") != 1 || !strings.HasSuffix(string(line), "\n") {
		t.Errorf("spec line %q: want one line, ending in its newline", line)
	}
	if strings.Contains(string(line), spec.Dir) {
		t.Errorf("spec line %q names the template, which stays the node's", line)
	}

	got, err := decodeSpec(string(line), 7)
	if err != nil {
		t.Fatalf("decodeSpec: %v", err)
	}
	want := spec
	want.Dir = "" // the supervisor runs the server in its world
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decodeSpec = %+v, want %+v", got, want)
	}
}

func TestDecodeSpecRefuses(t *testing.T) {
	tests := []struct {
		name, line, want string
	}{
		{name: "not JSON", line: "java\n", want: "invalid"},
		{name: "an unknown field", line: `{"jar": "server.jar", "template": "/etc"}` + "\n", want: "unknown field"},
		{name: "two specs", line: `{"jar": "a.jar"}{"jar": "b.jar"}` + "\n", want: "data after"},
		{name: "a wrong type", line: `{"mem_limit_mb": "1G"}` + "\n", want: "cannot unmarshal"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := decodeSpec(tt.line, 1); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("decodeSpec = %v, want an error with %q", err, tt.want)
			}
		})
	}
}
