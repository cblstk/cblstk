package systemd

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// unitFiles returns the files Units makes, by name.
func unitFiles(t *testing.T, mode Mode, binary, data string) map[string]string {
	t.Helper()
	files, err := Units(mode, binary, data)
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	byName := map[string]string{}
	for _, f := range files {
		byName[f.Name] = f.Content
	}
	return byName
}

// wantLines checks that content holds every line in want, and none in
// unwanted, each as a whole line.
func wantLines(t *testing.T, name, content string, want, unwanted []string) {
	t.Helper()
	lines := strings.Split(content, "\n")
	for _, w := range want {
		if !slices.Contains(lines, w) {
			t.Errorf("%s lacks the line %q", name, w)
		}
	}
	for _, u := range unwanted {
		if slices.Contains(lines, u) {
			t.Errorf("%s has the line %q", name, u)
		}
	}
}

func TestUnitsSystem(t *testing.T) {
	files := unitFiles(t, ModeSystem, "/usr/local/bin/cblstk", "/var/lib/cblstk")

	names := make([]string, 0, len(files))
	for name, content := range files {
		names = append(names, name)
		if !strings.Contains(strings.SplitN(content, "\n", 2)[0], GeneratedMarker) {
			t.Errorf("%s: first line lacks %q", name, GeneratedMarker)
		}
	}
	slices.Sort(names)
	if want := []string{"49-cblstk-limit.rules", "50-cblstk.rules", "cblstk-dbus.conf", "cblstk-files@.service", "cblstk-limit@.service", "cblstk-server@.service", "cblstk.conf", "cblstk.service"}; !slices.Equal(names, want) {
		t.Errorf("files = %q, want %q", names, want)
	}

	wantLines(t, "cblstk-server@.service", files["cblstk-server@.service"], []string{
		"Type=notify",
		"NotifyAccess=main",
		"ExecStart=/usr/local/bin/cblstk run-server -id %i",
		"TimeoutStartSec=5min",
		"Environment=CBLSTK_NODE_USER=cblstk",
		"DynamicUser=yes",
		"User=cblstk-s%i",
		"StateDirectory=cblstk-servers/%i",
		"RuntimeDirectory=cblstk-servers/%i",
		"RuntimeDirectoryMode=0755",
		"WorkingDirectory=%S/cblstk-servers/%i",
		"KillMode=mixed",
		"TimeoutStopSec=110",
		"SuccessExitStatus=143",
		"OOMPolicy=stop",
		"MemorySwapMax=0",
		"NoNewPrivileges=yes",
		"ProtectSystem=strict",
		"ProtectHome=yes",
		"PrivateTmp=yes",
		"PrivateDevices=yes",
		"CapabilityBoundingSet=",
		"InaccessiblePaths=-/run/cblstk",
		"InaccessiblePaths=-/var/lib/cblstk",
		"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6",
	}, []string{"MemoryDenyWriteExecute=yes", "WantedBy=multi-user.target"})

	// The files unit runs as the server's own user, on the same world, with
	// the same hardening and no network; its sockets are its own, so
	// stopping it never removes the server's.
	wantLines(t, "cblstk-files@.service", files["cblstk-files@.service"], []string{
		"Type=notify",
		"NotifyAccess=main",
		"ExecStart=/usr/local/bin/cblstk run-files -id %i",
		"RuntimeMaxSec=6h",
		"MemoryMax=512M",
		"Environment=GOMEMLIMIT=384MiB",
		"Environment=CBLSTK_NODE_USER=cblstk",
		"DynamicUser=yes",
		"User=cblstk-s%i",
		"StateDirectory=cblstk-servers/%i",
		"StateDirectoryMode=0700",
		"RuntimeDirectory=cblstk-files/%i",
		"RuntimeDirectoryMode=0755",
		"WorkingDirectory=%S/cblstk-servers/%i",
		"Restart=no",
		"NoNewPrivileges=yes",
		"ProtectSystem=strict",
		"ProtectHome=yes",
		"PrivateTmp=yes",
		"PrivateDevices=yes",
		"CapabilityBoundingSet=",
		"InaccessiblePaths=-/run/cblstk",
		"InaccessiblePaths=-/var/lib/cblstk",
		"MemoryDenyWriteExecute=yes",
		"PrivateNetwork=yes",
		"RestrictAddressFamilies=AF_UNIX",
	}, []string{"RuntimeDirectory=cblstk-servers/%i", "WantedBy=multi-user.target"})

	// The limit unit is the one cblstk runs as root: it takes nothing but its
	// name, may be started as often as servers are, and leaves nothing
	// loaded. It keeps no capability and reaches no network.
	wantLines(t, "cblstk-limit@.service", files["cblstk-limit@.service"], []string{
		"Type=oneshot",
		"ExecStart=/usr/local/bin/cblstk set-limit -mode system -limit %i",
		"TimeoutStartSec=30s",
		"StartLimitIntervalSec=0",
		"CollectMode=inactive-or-failed",
		"NoNewPrivileges=yes",
		"ProtectSystem=strict",
		"ProtectHome=yes",
		"PrivateTmp=yes",
		"PrivateDevices=yes",
		"CapabilityBoundingSet=",
		"InaccessiblePaths=-/run/cblstk",
		"InaccessiblePaths=-/var/lib/cblstk",
		"MemoryDenyWriteExecute=yes",
		"PrivateNetwork=yes",
		"RestrictAddressFamilies=AF_UNIX",
	}, []string{"WantedBy=multi-user.target"})
	if unit := files["cblstk-limit@.service"]; strings.Contains(unit, "EnvironmentFile=") || strings.Contains(unit, "User=") {
		t.Errorf("cblstk-limit@.service reads a file or runs as another user:\n%s", unit)
	}

	wantLines(t, "cblstk.service", files["cblstk.service"], []string{
		"User=cblstk",
		"Group=cblstk",
		// An env file from before v0.7.3 doesn't have it.
		"Environment=CBLSTK_UPDATE_CHECK=true",
		"EnvironmentFile=/etc/cblstk/cblstk.env",
		"ExecStart=/usr/local/bin/cblstk all -runner systemd -data /var/lib/cblstk -addr unix:/run/cblstk/panel.sock -public-url ${CBLSTK_PUBLIC_URL} -socket-group ${CBLSTK_PROXY_GROUP} -update-check=${CBLSTK_UPDATE_CHECK}",
		"StateDirectory=cblstk",
		"StateDirectoryMode=0700",
		"RuntimeDirectory=cblstk",
		"RuntimeDirectoryMode=0755",
		"WantedBy=multi-user.target",
	}, nil)

	wantLines(t, "cblstk.conf", files["cblstk.conf"], []string{`u cblstk - "cblstk panel and node" /var/lib/cblstk`}, nil)

	rule := files["50-cblstk.rules"]
	for _, want := range []string{
		`action.id !== "org.freedesktop.systemd1.manage-units"`,
		`subject.user !== "cblstk"`,
		`/^cblstk-server@[0-9]+\.service$/`,
		// systemctl clean asks for "ref" before "clean": it holds the unit
		// while it waits for the clean to end.
		`["start", "stop", "reset-failed", "clean", "ref"]`,
		// The files unit gets no clean: a world is removed through its
		// server's unit.
		`/^cblstk-files@[0-9]+\.service$/`,
		`["start", "stop", "reset-failed"]`,
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("polkit rule lacks %q:\n%s", want, rule)
		}
	}
	// It covers every property of a unit, not only the memory limit: the
	// limit unit sets that one.
	if strings.Contains(rule, "set-property") {
		t.Errorf("polkit rule allows set-property:\n%s", rule)
	}
	// The limit unit's grant is a file of its own, so an install.sh from
	// before the unit, which knows neither file, can't install the grant
	// without the unit.
	if strings.Contains(rule, "cblstk-limit@") {
		t.Errorf("50-cblstk.rules names the limit unit:\n%s", rule)
	}
	limitRule := files["49-cblstk-limit.rules"]
	for _, want := range []string{
		`action.id === "org.freedesktop.systemd1.manage-units"`,
		`subject.user === "cblstk"`,
		`/^cblstk-limit@[0-9]+-[0-9]+\.service$/.test(action.lookup("unit"))`,
		`action.lookup("verb") === "start"`,
		"return polkit.Result.NOT_HANDLED;", // 50-cblstk.rules decides the rest
	} {
		if !strings.Contains(limitRule, want) {
			t.Errorf("limit rule lacks %q:\n%s", want, limitRule)
		}
	}
}

// systemd's own D-Bus policy lets only root send it CleanUnit: the message
// would never reach polkit. cblstk may send that one, and nothing else new.
func TestUnitsLetCblstkAskForAClean(t *testing.T) {
	type rule struct {
		Destination string `xml:"send_destination,attr"`
		Interface   string `xml:"send_interface,attr"`
		Member      string `xml:"send_member,attr"`
	}
	var got struct {
		XMLName  xml.Name `xml:"busconfig"`
		Policies []struct {
			User  string `xml:"user,attr"`
			Allow []rule `xml:"allow"`
		} `xml:"policy"`
	}
	content := unitFiles(t, ModeSystem, "/usr/local/bin/cblstk", "/var/lib/cblstk")["cblstk-dbus.conf"]
	if err := xml.Unmarshal([]byte(content), &got); err != nil {
		t.Fatalf("cblstk-dbus.conf: %v\n%s", err, content)
	}
	if len(got.Policies) != 1 || got.Policies[0].User != "cblstk" {
		t.Fatalf("policies = %+v, want one, for the user cblstk", got.Policies)
	}
	want := []rule{{Destination: "org.freedesktop.systemd1", Interface: "org.freedesktop.systemd1.Manager", Member: "CleanUnit"}}
	if !slices.Equal(got.Policies[0].Allow, want) {
		t.Errorf("cblstk may send %+v, want %+v", got.Policies[0].Allow, want)
	}
}

func TestUnitsOtherDataDirectory(t *testing.T) {
	files := unitFiles(t, ModeSystem, "/opt/cblstk/cblstk", "/var/lib/games/cblstk")
	wantLines(t, "cblstk-server@.service", files["cblstk-server@.service"], []string{
		"ExecStart=/opt/cblstk/cblstk run-server -id %i",
		"InaccessiblePaths=-/var/lib/games/cblstk",
	}, nil)
	wantLines(t, "cblstk-files@.service", files["cblstk-files@.service"], []string{
		"ExecStart=/opt/cblstk/cblstk run-files -id %i",
		"InaccessiblePaths=-/var/lib/games/cblstk",
	}, nil)
	wantLines(t, "cblstk.service", files["cblstk.service"], []string{"StateDirectory=games/cblstk"}, nil)
	wantLines(t, "cblstk.conf", files["cblstk.conf"], []string{`u cblstk - "cblstk panel and node" /var/lib/games/cblstk`}, nil)
}

func TestUnitsUser(t *testing.T) {
	files := unitFiles(t, ModeUser, "/home/dev/cblstk/dist/cblstk", "/home/dev/cblstk/dev-data")

	if len(files) != 3 {
		t.Errorf("user mode makes %d files, want the server, files and limit units", len(files))
	}
	wantLines(t, "cblstk-limit@.service", files["cblstk-limit@.service"], []string{
		"Type=oneshot",
		"ExecStart=/home/dev/cblstk/dist/cblstk set-limit -mode user -limit %i",
		"StartLimitIntervalSec=0",
	}, []string{"PrivateNetwork=yes", "InaccessiblePaths=-/home/dev/cblstk/dev-data"})
	wantLines(t, "cblstk-files@.service", files["cblstk-files@.service"], []string{
		"Type=notify",
		"ExecStart=/home/dev/cblstk/dist/cblstk run-files -id %i",
		"StateDirectory=cblstk-servers/%i",
		"RuntimeDirectory=cblstk-files/%i",
	}, []string{
		"DynamicUser=yes",
		"User=cblstk-s%i",
		"Environment=CBLSTK_NODE_USER=cblstk",
		"PrivateNetwork=yes",
	})
	wantLines(t, "cblstk-server@.service", files["cblstk-server@.service"], []string{
		"Type=notify",
		"ExecStart=/home/dev/cblstk/dist/cblstk run-server -id %i",
		"TimeoutStartSec=5min",
		"StateDirectory=cblstk-servers/%i",
		"RuntimeDirectory=cblstk-servers/%i",
		"WorkingDirectory=%S/cblstk-servers/%i",
		"KillMode=mixed",
		"TimeoutStopSec=110",
		"MemorySwapMax=0",
	}, []string{
		// A user manager has no other users to switch to: the console
		// accepts only the user running it.
		"DynamicUser=yes",
		"User=cblstk-s%i",
		"Environment=CBLSTK_NODE_USER=cblstk",
		"InaccessiblePaths=-/home/dev/cblstk/dev-data",
	})
}

func TestUnitsRefuses(t *testing.T) {
	tests := []struct {
		name         string
		mode         Mode
		binary, data string
	}{
		{name: "relative binary", mode: ModeSystem, binary: "cblstk", data: "/var/lib/cblstk"},
		{name: "relative data", mode: ModeUser, binary: "/bin/cblstk", data: "dev-data"},
		{name: "a space", mode: ModeUser, binary: "/home/a b/cblstk", data: "/srv"},
		{name: "a systemd specifier", mode: ModeUser, binary: "/bin/cblstk", data: "/srv/%h"},
		{name: "an environment variable", mode: ModeUser, binary: "/bin/$HOME", data: "/srv"},
		{name: "a newline", mode: ModeUser, binary: "/bin/cblstk\nExecStartPre=/bin/sh", data: "/srv"},
		{name: "a parent directory", mode: ModeUser, binary: "/bin/cblstk", data: "/srv/../etc"},
		{name: "system data outside /var/lib", mode: ModeSystem, binary: "/bin/cblstk", data: "/srv/cblstk"},
		{name: "system data that is /var/lib", mode: ModeSystem, binary: "/bin/cblstk", data: "/var/lib"},
		{name: "an unknown mode", mode: Mode(9), binary: "/bin/cblstk", data: "/srv"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if files, err := Units(tt.mode, tt.binary, tt.data); err == nil {
				t.Errorf("Units(%q, %q) = %d files, want an error", tt.binary, tt.data, len(files))
			}
		})
	}
}

func TestParseMode(t *testing.T) {
	tests := []struct {
		give    string
		want    Mode
		wantErr bool
	}{
		{give: "system", want: ModeSystem},
		{give: "user", want: ModeUser},
		{give: "", wantErr: true},
		{give: "System", wantErr: true},
		{give: "root", wantErr: true},
	}
	for _, tt := range tests {
		got, err := ParseMode(tt.give)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("ParseMode(%q) = %v, %v; want %v, error %t", tt.give, got, err, tt.want, tt.wantErr)
		}
	}
}

// TestDeployFilesAreCurrent keeps deploy/, which install.sh installs, the
// same as what cblstk units makes with its defaults. Run make deploy after
// changing a unit.
func TestDeployFilesAreCurrent(t *testing.T) {
	files, err := Units(ModeSystem, DefaultBinary, DefaultData)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		got, err := os.ReadFile(filepath.Join("..", "..", "..", "deploy", f.Name))
		if err != nil {
			t.Errorf("%v: run make deploy", err)
			continue
		}
		if string(got) != f.Content {
			t.Errorf("deploy/%s differs from what cblstk units makes: run make deploy", f.Name)
		}
	}
}
