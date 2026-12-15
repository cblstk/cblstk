package systemd

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func TestSupervisorFromEnv(t *testing.T) {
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

	sup, err := SupervisorFromEnv(3, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("SupervisorFromEnv: %v", err)
	}
	if sup.ID != 3 {
		t.Errorf("ID = %d, want 3", sup.ID)
	}
	if sup.World != "/var/lib/cblstk-servers/3" {
		t.Errorf("World = %q", sup.World)
	}
	if want := filepath.Join("/run/cblstk-servers/3", SocketName); sup.consolePath() != want {
		t.Errorf("console socket = %q, want %q", sup.consolePath(), want)
	}
	if want := filepath.Join("/run/cblstk-servers/3", ProvisionName); sup.provisionPath() != want {
		t.Errorf("provision socket = %q, want %q", sup.provisionPath(), want)
	}
	if sup.NodeUID != os.Getuid() {
		t.Errorf("NodeUID = %d, want %d (%s)", sup.NodeUID, os.Getuid(), me.Username)
	}
	if sup.Notify != "/run/systemd/notify" {
		t.Errorf("Notify = %q", sup.Notify)
	}
}

func TestSupervisorFromEnvWithoutNodeUserAcceptsOnlyItself(t *testing.T) {
	env := map[string]string{"STATE_DIRECTORY": "/s", "RUNTIME_DIRECTORY": "/r"}

	sup, err := SupervisorFromEnv(1, func(k string) string { return env[k] })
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
			env := map[string]string{}
			for k, v := range ok {
				env[k] = v
			}
			for k, v := range tt.set {
				env[k] = v
			}
			if _, err := SupervisorFromEnv(1, func(k string) string { return env[k] }); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("SupervisorFromEnv = %v, want an error naming %q", err, tt.want)
			}
		})
	}
}

func TestFilesHelperFromEnv(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"STATE_DIRECTORY":   "/var/lib/cblstk-servers/3",
		"RUNTIME_DIRECTORY": "/run/cblstk-files/3",
		"CBLSTK_NODE_USER":  me.Username,
		"NOTIFY_SOCKET":     "/run/systemd/notify",
	}

	h, err := FilesHelperFromEnv(3, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("FilesHelperFromEnv: %v", err)
	}
	want := FilesHelper{ID: 3, World: "/var/lib/cblstk-servers/3", Runtime: "/run/cblstk-files/3", NodeUID: os.Getuid(), Notify: "/run/systemd/notify"}
	if *h != want {
		t.Errorf("FilesHelperFromEnv = %+v, want %+v", *h, want)
	}
}

func TestFilesHelperFromEnvRefusesWhatTheSupervisorDoes(t *testing.T) {
	env := map[string]string{"STATE_DIRECTORY": "/s", "RUNTIME_DIRECTORY": "r"}
	if _, err := FilesHelperFromEnv(1, func(k string) string { return env[k] }); err == nil || !strings.Contains(err.Error(), "RUNTIME_DIRECTORY") {
		t.Errorf("FilesHelperFromEnv = %v, want an error naming RUNTIME_DIRECTORY", err)
	}
}
