package runner

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

const (
	argsFile     = "libraries/net/fake/1/unix_args.txt"
	installLine  = "args: -Xmx512M -jar server.jar --installServer"
	fromArgsFile = "args: -XX:+UseG1GC -Xmx512M @" + argsFile + " --port 25565 nogui"
)

// installSpec is fakeSpec for a server whose jar is an installer, which
// leaves argsFile.
func installSpec(t *testing.T, dir string) Spec {
	t.Helper()
	t.Setenv("FAKEMC_INSTALLS", argsFile)
	s := fakeSpec(dir)
	s.ArgsFile = argsFile
	return s
}

func (c *console) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

// runOnce starts spec, waits until it is up, stops it, and returns its
// output.
func runOnce(t *testing.T, spec Spec, root string) string {
	t.Helper()
	inst, out := start(t, spec, root)
	out.waitFor(t, "Done (")
	if err := inst.Stop(t.Context()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if code := waitExit(t, inst); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	<-out.closed
	return out.String()
}

func TestAnInstallerRunsOnceBeforeItsServer(t *testing.T) {
	root, dir := newServerDir(t)
	spec := installSpec(t, dir)

	first := runOnce(t, spec, root)
	installed, started := strings.Index(first, installLine), strings.Index(first, fromArgsFile)
	if installed < 0 || started < installed {
		t.Errorf("the first start's output:\n%s\nwant the installer's run, then the server's", first)
	}
	if second := runOnce(t, spec, root); strings.Contains(second, "--installServer") || !strings.Contains(second, fromArgsFile) {
		t.Errorf("the second start's output:\n%s\nwant only the server's run", second)
	}

	// An upgrade brings another installer.
	if err := os.Rename(filepath.Join(dir, "server.jar"), filepath.Join(dir, "newer.jar")); err != nil {
		t.Fatal(err)
	}
	spec.Jar = "newer.jar"
	if third := runOnce(t, spec, root); !strings.Contains(third, "-jar newer.jar --installServer") {
		t.Errorf("the output after an upgrade:\n%s\nwant the new installer's run", third)
	}

	// What the installer left is gone, though its marker is not.
	if err := os.RemoveAll(filepath.Join(dir, "libraries")); err != nil {
		t.Fatal(err)
	}
	if fourth := runOnce(t, spec, root); !strings.Contains(fourth, "--installServer") {
		t.Errorf("the output without libraries:\n%s\nwant the installer's run", fourth)
	}
}

func TestTheConsoleReachesTheServerAfterAnInstall(t *testing.T) {
	root, dir := newServerDir(t)
	inst, out := start(t, installSpec(t, dir), root)
	out.waitFor(t, "Done (")
	if err := inst.SendCommand("say hi"); err != nil {
		t.Fatalf("SendCommand: %v", err)
	}
	out.waitFor(t, "command: say hi")
	if _, err := inst.Stats(); err != nil {
		t.Errorf("Stats: %v", err)
	}
}

func TestAnInstallThatFailsStartsNoServer(t *testing.T) {
	t.Run("the installer's exit code is the server's", func(t *testing.T) {
		root, dir := newServerDir(t)
		spec := installSpec(t, dir)
		t.Setenv("FAKEMC_INSTALL_CODE", "3")
		inst, out := start(t, spec, root)
		if code := waitExit(t, inst); code != 3 {
			t.Errorf("exit code = %d, want 3", code)
		}
		<-out.closed
		if strings.Contains(out.String(), "@"+argsFile) {
			t.Errorf("the server started after a failed install:\n%s", out)
		}
		t.Setenv("FAKEMC_INSTALL_CODE", "0")
		if again := runOnce(t, spec, root); !strings.Contains(again, "--installServer") {
			t.Errorf("the output of the next start:\n%s\nwant another install", again)
		}
	})
	t.Run("an installer that leaves no args file", func(t *testing.T) {
		root, dir := newServerDir(t)
		spec := installSpec(t, dir)
		t.Setenv("FAKEMC_INSTALLS", "")
		inst, out := start(t, spec, root)
		if code, err := inst.Wait(); code != -1 || err == nil || !strings.Contains(err.Error(), argsFile) {
			t.Errorf("Wait = %d, %v; want -1 and an error naming the args file", code, err)
		}
		<-out.closed
		if got := out.String(); !strings.Contains(got, "[cblstk]") || !strings.Contains(got[strings.Index(got, "[cblstk]"):], argsFile) {
			t.Errorf("the console:\n%s\nwant it to say what is missing", got)
		}
		if _, err := os.Lstat(filepath.Join(dir, world.InstalledMarker)); err == nil {
			t.Error("the world is marked installed")
		}
	})
}

// TestStopEndsAnInstall: an installer reads no console, so a stop does not
// wait for it to obey one, and the server never starts.
func TestStopEndsAnInstall(t *testing.T) {
	tests := []struct {
		name     string
		env      map[string]string
		grace    time.Duration // 0: newRunner's
		wantCode int
	}{
		{name: "SIGTERM", env: map[string]string{"FAKEMC_INSTALL_FOR": "1m"}, wantCode: 143},
		{name: "SIGKILL", env: map[string]string{"FAKEMC_INSTALL_FOR": "1m", "FAKEMC_IGNORE_TERM": "1"}, wantCode: -1},
		{name: "the installer ends first", env: map[string]string{"FAKEMC_INSTALL_FOR": "300ms", "FAKEMC_IGNORE_TERM": "1"}, grace: time.Minute, wantCode: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			root, dir := newServerDir(t)
			spec := installSpec(t, dir)
			spec.StopTimeout = time.Minute
			r := newRunner(root)
			r.KillGrace = orDefault(tt.grace, r.KillGrace)
			inst, out := startOn(t, r, spec)
			out.waitFor(t, "installing")

			if err := inst.Stop(t.Context()); err != nil {
				t.Fatalf("Stop: %v", err)
			}

			if code := waitExit(t, inst); code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			<-out.closed
			if strings.Contains(out.String(), "@"+argsFile) {
				t.Errorf("the server started after the stop:\n%s", out)
			}
		})
	}
}

// TestTheConsoleNamesNoPath checks what viewers read when an installer's
// server can't be started: what went wrong, but not where on the machine.
func TestTheConsoleNamesNoPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gone")
	err := (&install{dir: dir, jar: "forge.jar", argsFile: "args.txt"}).finish()
	if err == nil || !strings.Contains(err.Error(), dir) {
		t.Fatalf("finish = %v, want an error that names %s for the log", err, dir)
	}
	if got, want := consoleText(err), "installer: open: no such file or directory"; got != want {
		t.Errorf("console: %q, want %q", got, want)
	}
	if got := consoleText(errors.New("the installer left nothing")); got != "the installer left nothing" {
		t.Errorf("console: %q, want the error as it is", got)
	}
}

// TestAServerThatCannotStartAfterItsInstall covers a java that is gone by
// then: the exit has no code of the server's.
func TestAServerThatCannotStartAfterItsInstall(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "args.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	in := &install{dir: dir, jar: "forge.jar", argsFile: "args.txt"}
	code, err := (&process{installing: true}).serve(in, exec.Command(filepath.Join(dir, "java")), nil)
	if code != -1 || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("serve = %d, %v; want -1 and why", code, err)
	}
}
