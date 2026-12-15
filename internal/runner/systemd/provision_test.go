package systemd

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// fakeSupervisor answers Provision on the other end of a pipe: it sends
// request, reads everything the node sends until the tar stream ends, and
// answers result. It returns what it read.
func fakeSupervisor(t *testing.T, conn net.Conn, request, result string) <-chan string {
	t.Helper()
	got := make(chan string, 1)
	go func() {
		defer func() { _ = conn.Close() }()
		if _, err := io.WriteString(conn, request); err != nil {
			got <- ""
			return
		}
		r := bufio.NewReader(conn)
		var read bytes.Buffer
		line, _ := readLine(r, maxSpecSize)
		read.WriteString(line)
		_ = unpackTemplate(io.TeeReader(r, &read), openRoot(t, t.TempDir()), jar, needAll)
		_, _ = io.WriteString(conn, result)
		got <- read.String()
	}()
	return got
}

func TestParseRequestTakesTheLinesAsWritten(t *testing.T) {
	// The request lines are the protocol between cblstk and its server
	// units, which may come from different versions: they never change.
	for line, want := range map[string]need{
		"cblstk-provision 2 full\n": needAll,
		"cblstk-provision 2 jar\n":  needJar,
	} {
		if got, err := parseRequest(line); got != want || err != nil {
			t.Errorf("parseRequest(%q) = %v, %v; want %v", line, got, err, want)
		}
	}
}

func TestReadLine(t *testing.T) {
	const limit = 8 // bytes, the newline included
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "ok\nrest", want: "ok\n"},
		{in: strings.Repeat("a", limit-1) + "\n", want: strings.Repeat("a", limit-1) + "\n"},
		{in: strings.Repeat("a", limit) + "\n", wantErr: true},
		{in: "no newline", wantErr: true},
		{in: "", wantErr: true},
	}
	for _, tt := range tests {
		got, err := readLine(bufio.NewReader(strings.NewReader(tt.in)), limit)
		if got != tt.want || (err != nil) != tt.wantErr {
			t.Errorf("readLine(%q) = %q, %v; want %q, error %t", tt.in, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestProvisionRefusesARequestItDoesNotKnow(t *testing.T) {
	tests := []struct{ name, request string }{
		{name: "another version", request: "cblstk-provision 2 full\n"},
		{name: "another need", request: "cblstk-provision 2 world\n"},
		{name: "an older version", request: "cblstk-provision 1 full\n"},
		{name: "no newline", request: "cblstk-provision 2 full"},
		{name: "too long", request: strings.Repeat("a", maxRequestLine) + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			node, sup := net.Pipe()
			go func() {
				_, _ = io.WriteString(sup, tt.request)
				_ = sup.Close()
			}()
			err := Provision(node, newTemplateSpec(t, 1))
			if err == nil {
				t.Fatal("Provision: no error")
			}
			if !strings.Contains(err.Error(), "server 1") {
				t.Errorf("Provision = %v, want an error naming the server", err)
			}
		})
	}
}

func TestProvisionReportsTheSupervisorsResult(t *testing.T) {
	tests := []struct {
		result  string
		wantErr string
	}{
		{result: resultOK},
		{result: resultError, wantErr: "could not set up its world"},
		{result: "", wantErr: "result"}, // the supervisor hung up
		{result: "nope\n", wantErr: "could not set up its world"},
	}
	for _, tt := range tests {
		t.Run(strings.TrimSpace(tt.result), func(t *testing.T) {
			node, sup := net.Pipe()
			read := fakeSupervisor(t, sup, requestLine(needAll), tt.result)
			spec := newTemplateSpec(t, 2)
			err := Provision(node, spec)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("Provision: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("Provision = %v, want an error with %q", err, tt.wantErr)
			}
			if got := <-read; !strings.HasPrefix(got, `{"java_path":"`+spec.JavaPath+`"`) {
				t.Errorf("the supervisor read %q, want the spec line first", got)
			}
		})
	}
}

// fakeNode sends what a node would after reading the request line: sent,
// then it hangs up.
func fakeNode(conn net.Conn, sent []byte) {
	go func() {
		defer func() { _ = conn.Close() }()
		r := bufio.NewReader(conn)
		if _, err := readLine(r, maxRequestLine); err != nil {
			return
		}
		_, _ = conn.Write(sent)
	}()
}

func TestExchangeRefusesWhatTheNodeNeverSends(t *testing.T) {
	spec, err := encodeSpec(runner.Spec{JavaPath: "java", Jar: jar, MemLimitMB: 512, Port: 25565})
	if err != nil {
		t.Fatal(err)
	}
	template, _ := newTemplate(t, map[string]string{jar: "jar", "eula.txt": "eula=true\n"})
	var full bytes.Buffer
	if err := packTemplate(&full, template, jar, needAll); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		sent []byte
	}{
		{name: "nothing", sent: nil},
		{name: "a spec line too long", sent: []byte(`{"java_args": ["` + strings.Repeat("a", maxSpecSize) + `"]}` + "\n")},
		{name: "a bad spec", sent: []byte("{\"template\": \"/etc\"}\n")},
		{name: "a spec and no template", sent: spec},
		{name: "a template cut short", sent: append(append([]byte{}, spec...), full.Bytes()[:full.Len()/2]...)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			world := t.TempDir()
			sup, node := net.Pipe()
			fakeNode(node, tt.sent)
			if _, err := exchange(sup, openRoot(t, world), 1, needAll); err == nil {
				t.Error("exchange: no error")
			}
			_ = sup.Close()
			if _, err := os.Lstat(filepath.Join(world, templateMarker)); err == nil {
				t.Error("the marker was written")
			}
		})
	}
}

func TestExchangeGetsTheSpecAndTheTemplate(t *testing.T) {
	template, world := newTemplate(t, map[string]string{jar: "jar", "eula.txt": "eula=true\n"})
	want := runner.Spec{ID: 6, Dir: template, JavaPath: "/usr/bin/java", JavaArgs: []string{"-Xss1M"}, Jar: jar, MemLimitMB: 1024, Port: 25566}
	sup, node := net.Pipe()
	provisioned := make(chan error, 1)
	go func() { provisioned <- Provision(node, want) }()

	got, err := exchange(sup, openRoot(t, world), 6, needAll)
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if _, err := io.WriteString(sup, resultOK); err != nil {
		t.Fatal(err)
	}
	if err := <-provisioned; err != nil {
		t.Errorf("Provision: %v", err)
	}
	want.Dir = ""
	if !reflect.DeepEqual(got, want) {
		t.Errorf("spec = %+v, want %+v", got, want)
	}
	wantTree(t, world, map[string]string{jar: "jar", "eula.txt": "eula=true\n", templateMarker: ""})
}
