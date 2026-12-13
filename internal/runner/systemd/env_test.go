package systemd

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func TestSupervisorFromEnv(t *testing.T) {
	specs := t.TempDir()
	writeSpecFile(t, specs, 3, `{"template": "/srv/t", "java_path": "java", "jar": "server.jar", "mem_limit_mb": 512}`)
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"STATE_DIRECTORY":   "/var/lib/cblstk-servers/3",
		"RUNTIME_DIRECTORY": "/run/cblstk-servers/3",
		"CBLSTK_NODE_USER":  me.Username,
		"NOTIFY_SOCKET":     "/run/systemd/notify",
	}

	sup, err := SupervisorFromEnv(3, specs, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("SupervisorFromEnv: %v", err)
	}
	if sup.Spec.ID != 3 || sup.Spec.Dir != "/srv/t" {
		t.Errorf("spec = %+v, want server 3 with template /srv/t", sup.Spec)
	}
	if sup.World != "/var/lib/cblstk-servers/3" {
		t.Errorf("World = %q", sup.World)
	}
	if want := filepath.Join("/run/cblstk-servers/3", SocketName); sup.Socket != want {
		t.Errorf("Socket = %q, want %q", sup.Socket, want)
	}
	if sup.NodeUID != os.Getuid() {
		t.Errorf("NodeUID = %d, want %d (%s)", sup.NodeUID, os.Getuid(), me.Username)
	}
	if sup.Notify != "/run/systemd/notify" {
		t.Errorf("Notify = %q", sup.Notify)
	}
}

func TestSupervisorFromEnvWithoutNodeUserAcceptsOnlyItself(t *testing.T) {
	specs := t.TempDir()
	writeSpecFile(t, specs, 1, `{"jar": "server.jar"}`)
	env := map[string]string{"STATE_DIRECTORY": "/s", "RUNTIME_DIRECTORY": "/r"}

	sup, err := SupervisorFromEnv(1, specs, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("SupervisorFromEnv: %v", err)
	}
	if sup.NodeUID != os.Getuid() || sup.Notify != "" {
		t.Errorf("NodeUID %d, Notify %q; want %d and none", sup.NodeUID, sup.Notify, os.Getuid())
	}
}

func TestSupervisorFromEnvRefuses(t *testing.T) {
	ok := map[string]string{"STATE_DIRECTORY": "/s", "RUNTIME_DIRECTORY": "/r"}
	tests := []struct {
		name string
		set  map[string]string
		want string // in the error
	}{
		{name: "no state directory", set: map[string]string{"STATE_DIRECTORY": ""}, want: "STATE_DIRECTORY"},
		{name: "relative state directory", set: map[string]string{"STATE_DIRECTORY": "s"}, want: "STATE_DIRECTORY"},
		{name: "two state directories", set: map[string]string{"STATE_DIRECTORY": "/s:/t"}, want: "STATE_DIRECTORY"},
		{name: "no runtime directory", set: map[string]string{"RUNTIME_DIRECTORY": ""}, want: "RUNTIME_DIRECTORY"},
		{name: "relative runtime directory", set: map[string]string{"RUNTIME_DIRECTORY": "r"}, want: "RUNTIME_DIRECTORY"},
		{name: "unknown node user", set: map[string]string{"CBLSTK_NODE_USER": "no-such-user-cblstk"}, want: "no-such-user-cblstk"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			specs := t.TempDir()
			writeSpecFile(t, specs, 1, `{"jar": "server.jar"}`)
			env := map[string]string{}
			for k, v := range ok {
				env[k] = v
			}
			for k, v := range tt.set {
				env[k] = v
			}
			if _, err := SupervisorFromEnv(1, specs, func(k string) string { return env[k] }); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("SupervisorFromEnv = %v, want an error naming %q", err, tt.want)
			}
		})
	}
}

func TestSupervisorFromEnvNeedsTheSpec(t *testing.T) {
	env := map[string]string{"STATE_DIRECTORY": "/s", "RUNTIME_DIRECTORY": "/r"}
	if _, err := SupervisorFromEnv(1, t.TempDir(), func(k string) string { return env[k] }); err == nil {
		t.Error("SupervisorFromEnv without a spec file: no error")
	}
}
