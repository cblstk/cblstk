package systemd

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnitFromEnv(t *testing.T) {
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

	u, err := UnitFromEnv(3, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("UnitFromEnv: %v", err)
	}
	want := Unit{ID: 3, World: "/var/lib/cblstk-servers/3", Runtime: "/run/cblstk-servers/3", NodeUID: os.Getuid(), Notify: "/run/systemd/notify"}
	if u != want {
		t.Errorf("UnitFromEnv = %+v, want %+v (NodeUID is %s's)", u, want, me.Username)
	}
	sup := Supervisor{Unit: u}
	if want := filepath.Join("/run/cblstk-servers/3", SocketName); sup.consolePath() != want {
		t.Errorf("console socket = %q, want %q", sup.consolePath(), want)
	}
	if want := filepath.Join("/run/cblstk-servers/3", ProvisionName); sup.provisionPath() != want {
		t.Errorf("provision socket = %q, want %q", sup.provisionPath(), want)
	}
}

func TestUnitFromEnvWithoutNodeUserAcceptsOnlyItself(t *testing.T) {
	env := map[string]string{"STATE_DIRECTORY": "/s", "RUNTIME_DIRECTORY": "/r"}

	u, err := UnitFromEnv(1, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("UnitFromEnv: %v", err)
	}
	if u.NodeUID != os.Getuid() || u.Notify != "" {
		t.Errorf("NodeUID %d, Notify %q; want %d and none", u.NodeUID, u.Notify, os.Getuid())
	}
}

func TestUnitFromEnvRefuses(t *testing.T) {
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
			if _, err := UnitFromEnv(1, func(k string) string { return env[k] }); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("UnitFromEnv = %v, want an error naming %q", err, tt.want)
			}
		})
	}
}

func TestNodeUID(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		user    string
		want    int
		wantErr bool
	}{
		{name: "no name: this process", want: os.Getuid()},
		{name: "this user", user: me.Username, want: os.Getuid()},
		{name: "nobody by that name", user: "cblstk-no-such-user", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := nodeUID(tt.user)
			if got != tt.want || (err != nil) != tt.wantErr {
				t.Errorf("nodeUID(%q) = %d, %v; want %d, error %t", tt.user, got, err, tt.want, tt.wantErr)
			}
		})
	}
	if uid, err := uidOf(&user.User{Username: "x", Uid: "S-1-5-21"}); uid != 0 || err == nil {
		t.Errorf("uidOf a UID that is no number = %d, %v; want 0 and an error", uid, err)
	}
}
