package systemd

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// TestSystemdUserManager runs a server under the real systemd, through the
// user manager (systemctl --user), with fakemc for java. It installs the
// user-mode unit in $XDG_RUNTIME_DIR/systemd/user, which the user manager
// clears at logout, and removes it again. It runs only with
// CBLSTK_SYSTEMD_TEST=1.
func TestSystemdUserManager(t *testing.T) {
	if os.Getenv("CBLSTK_SYSTEMD_TEST") != "1" {
		t.Skip("set CBLSTK_SYSTEMD_TEST=1 to run a server under systemctl --user")
	}
	runtime := os.Getenv("XDG_RUNTIME_DIR")
	if runtime == "" {
		t.Skip("no XDG_RUNTIME_DIR: no user manager")
	}
	unitDir := filepath.Join(runtime, "systemd", "user")
	unitPath := filepath.Join(unitDir, unitPrefix+unitSuffix)
	limitPath := filepath.Join(unitDir, limitUnitPrefix+unitSuffix)
	for _, path := range []string{unitPath, limitPath} {
		if _, err := os.Stat(path); err == nil {
			t.Skipf("%s exists (make dev-systemd?): not replacing it", path)
		}
	}

	binDir, data := t.TempDir(), t.TempDir()
	binary := filepath.Join(binDir, "cblstk")
	if out, err := exec.Command("go", "build", "-o", binary, "../../../cmd/cblstk").CombinedOutput(); err != nil {
		t.Fatalf("build cblstk: %v\n%s", err, out)
	}
	files, err := Units(ModeUser, binary, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if path := filepath.Join(unitDir, f.Name); path == unitPath || path == limitPath {
			if err := os.WriteFile(path, []byte(f.Content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	r := &Runner{Mode: ModeUser, Runtime: runtime, Log: slog.New(slog.DiscardHandler)}
	ctx := context.Background()
	id := int64(900000 + os.Getpid()%100000) // far from any dev server's ID
	unit := UnitName(id)
	t.Cleanup(func() {
		for _, args := range [][]string{{"stop", unit}, {"reset-failed", unit}, {"clean", "--what=state", "--what=runtime", unit}, {"revert", unit}} {
			_, _ = r.systemctl(ctx, args...)
		}
		_ = os.Remove(unitPath)
		_ = os.Remove(limitPath)
		_, _ = r.systemctl(ctx, "daemon-reload")
		// Folders this test made, if nothing else is in them now.
		_ = os.Remove(unitDir)
		_ = os.Remove(filepath.Join(runtime, "systemd"))
		if home, err := os.UserHomeDir(); err == nil {
			_ = os.Remove(filepath.Join(home, ".local", "state", serversState))
		}
	})
	if _, err := r.systemctl(ctx, "daemon-reload"); err != nil {
		t.Fatal(err)
	}

	spec := newTemplateSpec(t, id)
	inst, err := r.Start(ctx, spec)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	out := collect(inst)
	out.waitFor(t, doneLine)
	if err := inst.SendCommand("say from systemd"); err != nil {
		t.Fatalf("SendCommand: %v", err)
	}
	out.waitFor(t, "command: say from systemd")

	props, err := inst.(*instance).show("MemoryMax", "MemorySwapMax")
	if err != nil {
		t.Fatal(err)
	}
	if want := strconv.Itoa(runner.CgroupLimitMB(spec.MemLimitMB) << 20); props["MemoryMax"] != want || props["MemorySwapMax"] != "0" {
		t.Errorf("MemoryMax %s, MemorySwapMax %s; want %s and 0", props["MemoryMax"], props["MemorySwapMax"], want)
	}
	if stats, err := inst.Stats(); err != nil || stats.RSSBytes <= 0 {
		t.Errorf("Stats = %+v, %v; want the unit's memory in use", stats, err)
	}

	// cblstk stops and starts again: the server keeps running and comes
	// back with its history.
	if err := inst.(runner.Detacher).Detach(); err != nil {
		t.Fatal(err)
	}
	if _, err := waitExit(t, inst); !errors.Is(err, runner.ErrDetached) {
		t.Errorf("Wait after Detach = %v, want ErrDetached", err)
	}
	adopted, err := r.Running(ctx)
	if err != nil {
		t.Fatalf("Running: %v", err)
	}
	var back runner.Instance
	for _, a := range adopted {
		if a.ID == id {
			back = a.Inst
		}
	}
	if back == nil {
		t.Fatalf("Running = %+v, lacks server %d", adopted, id)
	}
	backOut := collect(back)
	backOut.waitFor(t, "command: say from systemd")

	if err := back.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	backOut.waitClosed(t)
	if code, err := waitExit(t, back); code != 0 || err != nil {
		t.Errorf("Wait = %d, %v; want 0", code, err)
	}
	if !strings.Contains(backOut.String(), "Stopping the server") {
		t.Errorf("last output %q lacks the stop", backOut.String())
	}
	if state, _ := back.(*instance).show("ActiveState"); state["ActiveState"] != "inactive" {
		t.Errorf("unit ActiveState = %q, want inactive", state["ActiveState"])
	}

	// Its world goes for good, whether or not it is there.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	world := filepath.Join(home, ".local", "state", serversState, strconv.FormatInt(id, 10))
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
		world = filepath.Join(dir, serversState, strconv.FormatInt(id, 10))
	}
	if _, err := os.Stat(world); err != nil {
		t.Fatalf("the world before Remove: %v", err)
	}
	for range 2 {
		if err := r.Remove(ctx, spec); err != nil {
			t.Fatalf("Remove: %v", err)
		}
	}
	if _, err := os.Lstat(world); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the world after Remove: %v, want it gone", err)
	}
}
