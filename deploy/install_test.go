// Package deploy holds the files that install cblstk under systemd. Its
// tests run install.sh and update.sh into a scratch root, with stand-ins
// for systemctl, systemd-sysusers and curl: they never touch the machine.
package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// fakeTools are the commands the scripts run that change the system. Each
// logs its arguments to $CBLSTK_TEST_ROOT/calls. curl serves files from
// $FAKE_RELEASES, laid out as GitHub's release downloads. systemctl
// daemon-reload also notes the unit files and polkit rules there are then.
var fakeTools = map[string]string{
	"systemctl": `echo "systemctl $*" >> "$CBLSTK_TEST_ROOT/calls"
[ "$1" != daemon-reload ] || (cd "$CBLSTK_TEST_ROOT/etc" && find systemd polkit-1 -type f 2>/dev/null | sort) > "$CBLSTK_TEST_ROOT/at-reload"`,
	"systemd-sysusers": `echo "systemd-sysusers $*" >> "$CBLSTK_TEST_ROOT/calls"`,
	"curl": `out= url=
while [ $# -gt 0 ]; do
	case $1 in
	-o) out=$2; shift ;;
	https://*) url=$1 ;;
	esac
	shift
done
echo "curl $url" >> "$CBLSTK_TEST_ROOT/calls"
path=${url#https://github.com/cblstk/cblstk/releases/}
[ -f "$FAKE_RELEASES/$path" ] || { echo "curl: (22) 404 $url" >&2; exit 22; }
cp "$FAKE_RELEASES/$path" "$out"`,
}

// installer is a scratch machine to install cblstk on.
type installer struct {
	t        *testing.T
	root     string // CBLSTK_TEST_ROOT
	tools    string // the fake tools, first on PATH
	releases string // what the fake curl serves
	binary   string // a cblstk built from this tree
	arch     string // the release's name for this machine
	group    string // a group that exists here, as the proxy's
}

var builtBinary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "cblstk-deploy")
	if err != nil {
		panic(err)
	}
	builtBinary = filepath.Join(dir, "cblstk")
	if out, err := exec.Command("go", "build", "-o", builtBinary, "../cmd/cblstk").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func newInstaller(t *testing.T) *installer {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("running as root: the scripts must never be tested as root")
	}
	g, err := user.LookupGroupId(strconv.Itoa(os.Getgid()))
	if err != nil {
		t.Skipf("no name for group %d: %v", os.Getgid(), err)
	}
	in := &installer{t: t, root: t.TempDir(), tools: t.TempDir(), releases: t.TempDir(), binary: builtBinary, arch: runtime.GOARCH, group: g.Name}
	for name, body := range fakeTools {
		if err := os.WriteFile(filepath.Join(in.tools, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// What install.sh checks for: systemd running, polkit with rules.d, and
	// the kernel's memory controller.
	for _, dir := range []string{"run/systemd/system", "usr/share/polkit-1/rules.d", "sys/fs/cgroup"} {
		if err := os.MkdirAll(filepath.Join(in.root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	in.controllers("cpuset cpu io memory pids")
	return in
}

// controllers writes the cgroup controllers the kernel offers.
func (in *installer) controllers(list string) {
	in.t.Helper()
	if err := os.WriteFile(in.path("sys/fs/cgroup/cgroup.controllers"), []byte(list+"\n"), 0o644); err != nil {
		in.t.Fatal(err)
	}
}

// release publishes the built cblstk as release tag ("latest" for the
// latest), with a SHA256SUMS whose entry for this machine is sum, or the
// real one if sum is empty.
func (in *installer) release(tag, sum string) {
	in.t.Helper()
	dir := filepath.Join(in.releases, "download", tag)
	if tag == "latest" {
		dir = filepath.Join(in.releases, "latest", "download")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		in.t.Fatal(err)
	}
	data, err := os.ReadFile(in.binary)
	if err != nil {
		in.t.Fatal(err)
	}
	asset := "cblstk-linux-" + in.arch
	if err := os.WriteFile(filepath.Join(dir, asset), data, 0o644); err != nil {
		in.t.Fatal(err)
	}
	if sum == "" {
		h := sha256.Sum256(data)
		sum = hex.EncodeToString(h[:])
	}
	other := strings.Repeat("0", 64) + "  cblstk-linux-other\n"
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(other+sum+"  "+asset+"\n"), 0o644); err != nil {
		in.t.Fatal(err)
	}
}

// run runs script with args, as root would, in the scratch root.
func (in *installer) run(script string, args ...string) (string, error) {
	in.t.Helper()
	cmd := exec.Command("sh", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(),
		"CBLSTK_TEST_ROOT="+in.root,
		"FAKE_RELEASES="+in.releases,
		"PATH="+in.tools+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (in *installer) path(p string) string { return filepath.Join(in.root, p) }

func (in *installer) read(p string) string {
	in.t.Helper()
	data, err := os.ReadFile(in.path(p))
	if err != nil {
		in.t.Fatalf("read %s: %v", p, err)
	}
	return string(data)
}

// calls returns what the fake tools were asked, and forgets it.
func (in *installer) calls() []string {
	in.t.Helper()
	data, err := os.ReadFile(in.path("calls"))
	if err != nil && !os.IsNotExist(err) {
		in.t.Fatal(err)
	}
	_ = os.Remove(in.path("calls"))
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func (in *installer) wantCalls(want ...string) {
	in.t.Helper()
	if got := in.calls(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		in.t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// installed is every file install.sh writes, with its mode.
var installed = map[string]fs.FileMode{
	"usr/local/bin/cblstk":                                 0o755,
	"etc/systemd/system/cblstk.service":                    0o644,
	"etc/systemd/system/cblstk-server@.service":            0o644,
	"etc/systemd/system/cblstk-files@.service":             0o644,
	"etc/systemd/system/cblstk-limit@.service":             0o644,
	"etc/systemd/system/cblstk.service.d/proxy-group.conf": 0o644,
	"etc/polkit-1/rules.d/50-cblstk.rules":                 0o644,
	"etc/polkit-1/rules.d/49-cblstk-limit.rules":           0o644,
	"etc/dbus-1/system.d/cblstk-dbus.conf":                 0o644,
	"etc/sysusers.d/cblstk.conf":                           0o644,
	"etc/cblstk/cblstk.env":                                0o644,
}

func TestInstall(t *testing.T) {
	in := newInstaller(t)
	in.release("latest", "")
	out, err := in.run("install.sh", "--public-url", "https://panel.example", "--proxy-group", in.group)
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	for p, mode := range installed {
		info, err := os.Lstat(in.path(p))
		if err != nil {
			t.Errorf("%s: %v", p, err)
		} else if !info.Mode().IsRegular() || info.Mode().Perm() != mode {
			t.Errorf("%s is %v, want a file with mode %v", p, info.Mode(), mode)
		}
	}
	// The unit files are the binary's own.
	for _, f := range []string{"cblstk.service", "cblstk-server@.service", "cblstk-files@.service", "cblstk-limit@.service", "50-cblstk.rules", "49-cblstk-limit.rules", "cblstk-dbus.conf", "cblstk.conf"} {
		dst := map[string]string{"50-cblstk.rules": "etc/polkit-1/rules.d/", "49-cblstk-limit.rules": "etc/polkit-1/rules.d/", "cblstk-dbus.conf": "etc/dbus-1/system.d/", "cblstk.conf": "etc/sysusers.d/"}[f]
		if dst == "" {
			dst = "etc/systemd/system/"
		}
		want, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if got := in.read(dst + f); got != string(want) {
			t.Errorf("%s differs from deploy/%s", dst+f, f)
		}
	}
	wantEnv := "CBLSTK_PUBLIC_URL=https://panel.example\nCBLSTK_PROXY_GROUP=" + in.group + "\n"
	if got := in.read("etc/cblstk/cblstk.env"); !strings.HasSuffix(got, wantEnv) || !strings.HasPrefix(got, "# cblstk: written by install.sh") {
		t.Errorf("cblstk.env = %q, want the marker, then %q", got, wantEnv)
	}
	if got := in.read("etc/systemd/system/cblstk.service.d/proxy-group.conf"); !strings.Contains(got, "\n[Service]\nSupplementaryGroups="+in.group+"\n") {
		t.Errorf("proxy-group.conf = %q", got)
	}
	in.wantCalls(
		"curl https://github.com/cblstk/cblstk/releases/latest/download/cblstk-linux-"+in.arch,
		"curl https://github.com/cblstk/cblstk/releases/latest/download/SHA256SUMS",
		"systemd-sysusers "+in.path("etc/sysusers.d/cblstk.conf"),
		"systemctl daemon-reload",
		"systemctl reload dbus.service",
		"systemctl enable cblstk.service",
		"systemctl restart cblstk.service",
	)

	// The rules let cblstk start units by name, and systemd lets whoever may
	// start a name that has no file say what it runs. So systemd knows the
	// units before polkit gets the rules.
	atReload := in.read("at-reload")
	for _, unit := range []string{"cblstk-server@.service", "cblstk-files@.service", "cblstk-limit@.service"} {
		if !strings.Contains(atReload, unit) {
			t.Errorf("%s was not there at daemon-reload:\n%s", unit, atReload)
		}
	}
	if strings.Contains(atReload, ".rules") {
		t.Errorf("polkit had the rules before systemd had the units:\n%s", atReload)
	}

	// Again, with another URL: the same files, the new URL, a restart.
	out, err = in.run("install.sh", "--public-url", "https://mc.example:8443/", "--proxy-group", in.group)
	if err != nil {
		t.Fatalf("install.sh again: %v\n%s", err, out)
	}
	if got := in.read("etc/cblstk/cblstk.env"); !strings.Contains(got, "CBLSTK_PUBLIC_URL=https://mc.example:8443/\n") {
		t.Errorf("cblstk.env after the second run = %q", got)
	}
	if calls := in.calls(); calls[len(calls)-1] != "systemctl restart cblstk.service" {
		t.Errorf("second run's calls %q do not end with a restart", calls)
	}
}

func TestUpdate(t *testing.T) {
	in := newInstaller(t)
	in.release("latest", "")
	if out, err := in.run("install.sh", "--public-url", "https://panel.example", "--proxy-group", in.group); err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	env := in.read("etc/cblstk/cblstk.env")
	in.calls()
	in.release("v9.8.7", "")
	// An older cblstk is installed, replaced as the scripts replace it: by a
	// rename. Writing over the file would race with the kernel, which may
	// still hold it busy (ETXTBSY) for a moment after install.sh's
	// "cblstk version" has exited.
	old := in.path("usr/local/bin/.cblstk-old")
	if err := os.WriteFile(old, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, in.path("usr/local/bin/cblstk")); err != nil {
		t.Fatal(err)
	}
	// An install from before M4 has no files unit, one from before v0.5.2 no
	// D-Bus policy, and one from before v0.5.3 no limit unit; the update adds
	// them.
	added := []string{"etc/systemd/system/cblstk-files@.service", "etc/dbus-1/system.d/cblstk-dbus.conf", "etc/systemd/system/cblstk-limit@.service", "etc/polkit-1/rules.d/49-cblstk-limit.rules"}
	for _, p := range added {
		if err := os.Remove(in.path(p)); err != nil {
			t.Fatal(err)
		}
	}

	out, err := in.run("update.sh", "v9.8.7")
	if err != nil {
		t.Fatalf("update.sh: %v\n%s", err, out)
	}
	want, _ := os.ReadFile(in.binary)
	if in.read("usr/local/bin/cblstk") != string(want) {
		t.Error("update.sh did not install the release's binary")
	}
	if in.read("etc/cblstk/cblstk.env") != env {
		t.Error("update.sh changed cblstk.env")
	}
	for _, p := range added {
		if _, err := os.Stat(in.path(p)); err != nil {
			t.Errorf("update.sh did not install %s: %v", p, err)
		}
	}
	in.wantCalls(
		"curl https://github.com/cblstk/cblstk/releases/download/v9.8.7/cblstk-linux-"+in.arch,
		"curl https://github.com/cblstk/cblstk/releases/download/v9.8.7/SHA256SUMS",
		"systemd-sysusers "+in.path("etc/sysusers.d/cblstk.conf"),
		"systemctl daemon-reload",
		"systemctl reload dbus.service",
		"systemctl enable cblstk.service",
		"systemctl restart cblstk.service",
	)
	if _, err := os.Stat(in.path("usr/local/bin/.cblstk.cblstk-new")); err == nil {
		t.Error("the temporary binary was left behind")
	}
}

// Without the memory controller, systemd takes MemoryMax= but nothing
// enforces it, as on a Raspberry Pi by default. That is the owner's choice,
// so install.sh installs, and says so.
func TestInstallWarnsWithoutTheMemoryController(t *testing.T) {
	const warning = "memory limits are not enforced"
	tests := []struct {
		name    string
		prepare func(in *installer)
		warns   bool
	}{
		{name: "the memory controller", prepare: func(*installer) {}, warns: false},
		{name: "no memory controller", prepare: func(in *installer) { in.controllers("cpuset cpu io pids") }, warns: true},
		{name: "no cgroup v2", prepare: func(in *installer) { _ = os.Remove(in.path("sys/fs/cgroup/cgroup.controllers")) }, warns: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := newInstaller(t)
			in.release("latest", "")
			tt.prepare(in)
			out, err := in.run("install.sh", "--public-url", "https://panel.example", "--proxy-group", in.group)
			if err != nil {
				t.Fatalf("install.sh: %v\n%s", err, out)
			}
			if got := strings.Contains(out, warning); got != tt.warns {
				t.Errorf("install.sh warned %v, want %v:\n%s", got, tt.warns, out)
			}
			if tt.warns && !strings.Contains(out, "cgroup_enable=memory") {
				t.Errorf("the warning does not say how to enable the controller:\n%s", out)
			}
		})
	}
}

func TestInstallRefuses(t *testing.T) {
	tests := []struct {
		name    string
		script  string
		args    []string
		prepare func(in *installer)
		want    string
	}{
		{name: "no public URL", script: "install.sh", args: []string{"--proxy-group", "@group"}, want: "--public-url"},
		{name: "no proxy group", script: "install.sh", args: []string{"--public-url", "https://panel.example"}, want: "--proxy-group"},
		{name: "plain http", script: "install.sh", args: []string{"--public-url", "http://panel.example", "--proxy-group", "@group"}, want: "https://"},
		{name: "a path in the URL", script: "install.sh", args: []string{"--public-url", "https://panel.example/x", "--proxy-group", "@group"}, want: "https://"},
		{name: "a newline in the URL", script: "install.sh", args: []string{"--public-url", "https://panel.example\nCBLSTK_X=1", "--proxy-group", "@group"}, want: "https://"},
		{name: "a group that does not exist", script: "install.sh", args: []string{"--public-url", "https://panel.example", "--proxy-group", "no-such-group-cblstk"}, want: "no-such-group-cblstk"},
		{name: "a group name with spaces", script: "install.sh", args: []string{"--public-url", "https://panel.example", "--proxy-group", "a b"}, want: "group"},
		{name: "a version that is not one", script: "update.sh", args: []string{"--version", "../../evil"}, want: "version"},
		{name: "an unknown flag", script: "install.sh", args: []string{"--force"}, want: "--force"},
		{name: "update before install", script: "update.sh", want: "install.sh"},
		{
			name: "no systemd", script: "install.sh", args: []string{"--public-url", "https://panel.example", "--proxy-group", "@group"},
			prepare: func(in *installer) { _ = os.RemoveAll(in.path("run/systemd")) }, want: "systemd",
		},
		{
			name: "no polkit rules", script: "install.sh", args: []string{"--public-url", "https://panel.example", "--proxy-group", "@group"},
			prepare: func(in *installer) { _ = os.RemoveAll(in.path("usr/share/polkit-1")) }, want: "polkit",
		},
		{
			name: "a checksum that does not match", script: "install.sh", args: []string{"--public-url", "https://panel.example", "--proxy-group", "@group"},
			prepare: func(in *installer) { in.release("latest", strings.Repeat("ab", 32)) }, want: "checksum",
		},
		{
			name: "no checksum for this machine", script: "install.sh", args: []string{"--public-url", "https://panel.example", "--proxy-group", "@group"},
			prepare: func(in *installer) {
				in.release("latest", "")
				sums := filepath.Join(in.releases, "latest", "download", "SHA256SUMS")
				_ = os.WriteFile(sums, []byte(strings.Repeat("0", 64)+"  cblstk-linux-other\n"), 0o644)
			},
			want: "checksum",
		},
		{
			name: "a unit cblstk did not write", script: "install.sh", args: []string{"--public-url", "https://panel.example", "--proxy-group", "@group"},
			prepare: func(in *installer) {
				in.release("latest", "")
				_ = os.MkdirAll(in.path("etc/systemd/system"), 0o755)
				_ = os.WriteFile(in.path("etc/systemd/system/cblstk.service"), []byte("[Service]\nExecStart=/bin/mine\n"), 0o644)
			},
			want: "not overwriting",
		},
		{
			name: "a link where a unit goes", script: "install.sh", args: []string{"--public-url", "https://panel.example", "--proxy-group", "@group"},
			prepare: func(in *installer) {
				in.release("latest", "")
				_ = os.MkdirAll(in.path("etc/systemd/system"), 0o755)
				_ = os.Symlink("/etc/passwd", in.path("etc/systemd/system/cblstk.service"))
			},
			want: "not overwriting",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := newInstaller(t)
			if tt.prepare != nil {
				tt.prepare(in)
			}
			for i, a := range tt.args {
				if a == "@group" {
					tt.args[i] = in.group
				}
			}
			before := in.tree()
			out, err := in.run(tt.script, tt.args...)
			if err == nil || !strings.Contains(out, tt.want) {
				t.Errorf("%s %q = %v\n%s\nwant a failure that mentions %q", tt.script, tt.args, err, out, tt.want)
			}
			if after := in.tree(); after != before {
				t.Errorf("%s changed the root:\nbefore %s\nafter  %s", tt.script, before, after)
			}
			for _, c := range in.calls() {
				if strings.HasPrefix(c, "systemctl") || strings.HasPrefix(c, "systemd-sysusers") {
					t.Errorf("a refused run called %q", c)
				}
			}
		})
	}
}

func TestInstallNeedsRoot(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("running as root")
	}
	cmd := exec.Command("sh", "install.sh", "--public-url", "https://panel.example", "--proxy-group", "x")
	cmd.Env = append(os.Environ(), "CBLSTK_TEST_ROOT=")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "root") {
		t.Errorf("install.sh as a user = %v\n%s\nwant a refusal that asks for root", err, out)
	}
}

// tree lists every path under the root but the calls log, with its mode
// and size, to show whether a run changed anything.
func (in *installer) tree() string {
	in.t.Helper()
	var b strings.Builder
	_ = filepath.WalkDir(in.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == in.path("calls") {
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil {
			return nil
		}
		size := "" // a directory's size changes with what it held, the calls log included
		if !info.IsDir() {
			size = strconv.FormatInt(info.Size(), 10)
		}
		fmt.Fprintf(&b, "%s %v %s;", strings.TrimPrefix(p, in.root), info.Mode(), size)
		return nil
	})
	return b.String()
}
