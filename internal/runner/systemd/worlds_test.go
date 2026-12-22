package systemd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// restoreInto restores backup into a new directory and returns it.
func restoreInto(t *testing.T, backup io.Reader) string {
	t.Helper()
	dir := t.TempDir()
	if err := world.Restore(backup, openRoot(t, dir)); err != nil {
		t.Fatalf("the backup does not restore: %v", err)
	}
	return dir
}

func TestRunnerPacksAStoppedServer(t *testing.T) {
	f := newFakeSystemd(t)
	writeFiles(t, f.world(3), map[string]string{jar: "jar", "world/level.dat": "level"})
	var backup bytes.Buffer

	if err := f.runner().Pack(t.Context(), runner.Spec{ID: 3}, &backup); err != nil {
		t.Fatalf("Pack: %v", err)
	}

	wantTree(t, restoreInto(t, &backup), map[string]string{jar: "jar", "world/level.dat": "level", templateMarker: ""})
	if got := f.callsOf("start"); len(got) != 1 || !slices.Equal(got[0], []string{"start", "cblstk-files@3.service"}) {
		t.Errorf("starts = %q, want the files unit's", got)
	}
	if got := f.callsOf("reset-failed"); len(got) != 1 || got[0][1] != "cblstk-files@3.service" {
		t.Errorf("reset-failed = %q, want the files unit reset first", got)
	}
	if got := f.callsOf("set-property"); len(got) != 0 {
		t.Errorf("set-property = %q, want none: the polkit rule allows none on a files unit", got)
	}
	if got := f.state("cblstk-files@3.service"); got != "inactive" {
		t.Errorf("files unit %s after the pack, want inactive", got)
	}
}

func TestRunnerPacksARunningServer(t *testing.T) {
	f := newFakeSystemd(t)
	r := f.runner()
	inst, err := r.Start(t.Context(), newTemplateSpec(t, 4))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	collect(inst).waitFor(t, doneLine)
	var backup bytes.Buffer

	if err := r.Pack(t.Context(), runner.Spec{ID: 4}, &backup); err != nil {
		t.Fatalf("Pack: %v", err)
	}

	// The files unit sees the world the server runs in.
	wantTree(t, restoreInto(t, &backup), map[string]string{jar: "", templateMarker: ""})
	if got := f.state("cblstk-server@4.service"); got != "active" {
		t.Errorf("server unit %s after a live backup, want it still active", got)
	}
}

func TestRunnerRestoresAStoppedServer(t *testing.T) {
	f := newFakeSystemd(t)
	writeFiles(t, f.world(1), map[string]string{jar: "jar", "world/level.dat": "played since", "added-since.txt": ""})
	backup := packed(t, map[string]string{jar: "jar", "world/level.dat": "backed up"})

	if err := f.runner().Restore(t.Context(), runner.Spec{ID: 1}, backup); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	wantTree(t, f.world(1), map[string]string{jar: "jar", "world/level.dat": "backed up", templateMarker: ""})
}

// The lowest server ID is checked as any other: server 1 runs here.
func TestRunnerRefusesToRestoreARunningServer(t *testing.T) {
	f := newFakeSystemd(t)
	r := f.runner()
	inst, err := r.Start(t.Context(), newTemplateSpec(t, 1))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	collect(inst).waitFor(t, doneLine)

	err = r.Restore(t.Context(), runner.Spec{ID: 1}, packed(t, map[string]string{jar: "other"}))

	if err == nil || !strings.Contains(err.Error(), "active") {
		t.Errorf("Restore = %v, want a refusal naming the unit's state", err)
	}
	if f.unit("cblstk-files@1.service") != nil {
		t.Error("the files unit started for a running server")
	}
	wantTree(t, f.world(1), map[string]string{jar: "", templateMarker: ""})
}

func TestRunnerRemovesAWorld(t *testing.T) {
	f := newFakeSystemd(t)
	r := f.runner()
	t.Setenv("FAKEMC_CRASH_AFTER", "1ms")
	spec := newTemplateSpec(t, 1)
	inst, err := r.Start(t.Context(), spec)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	collect(inst).waitClosed(t)
	_, _ = waitExit(t, inst)
	if got := f.state("cblstk-server@1.service"); got != "failed" {
		t.Fatalf("the crashed server's unit is %s, want failed", got)
	}

	for range 2 { // again after a delete that failed later on
		if err := r.Remove(t.Context(), spec); err != nil {
			t.Fatalf("Remove: %v", err)
		}
	}

	if _, err := os.Lstat(f.world(1)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the world: %v, want it gone", err)
	}
	if got := f.callsOf("clean"); len(got) == 0 || !slices.Equal(got[0], []string{"clean", "--what=state", "cblstk-server@1.service"}) {
		t.Errorf("cleans = %q, want the state of the server's unit", got)
	}
	var reset []string
	for _, call := range f.callsOf("reset-failed") {
		reset = append(reset, call[1])
	}
	if !slices.Contains(reset, "cblstk-files@1.service") {
		t.Errorf("reset-failed = %q, want the files unit forgotten too", reset)
	}
	wantTree(t, spec.Dir, map[string]string{jar: ""}) // the template is the node's to remove
}

func TestRunnerRefusesToRemove(t *testing.T) {
	tests := []struct {
		name    string
		id      int64
		units   map[string]*fakeUnit
		failing string
		want    string
	}{
		{name: "a running server", id: 2, units: map[string]*fakeUnit{"cblstk-server@2.service": {active: "active"}}, want: "active"},
		{name: "a server being backed up", id: 2, units: map[string]*fakeUnit{"cblstk-files@2.service": {active: "activating"}}, want: "activating"},
		{name: "no ID", id: 0, want: runner.ErrInvalidSpec.Error()},
		{name: "systemd that says no", id: 2, failing: "clean", want: "Access denied"},
		{name: "a state it can't read", id: 2, failing: "show", want: "Access denied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeSystemd(t)
			for name, u := range tt.units {
				f.units[name] = u
			}
			writeFiles(t, f.world(2), map[string]string{"world/level.dat": "level"})
			if tt.failing != "" {
				f.fail[tt.failing] = errors.New("Access denied")
			}

			err := f.runner().Remove(t.Context(), runner.Spec{ID: tt.id})

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Remove = %v, want an error with %q", err, tt.want)
			}
			wantTree(t, f.world(2), map[string]string{"world/level.dat": "level"})
		})
	}
}

func TestRunnerFailsWhatTheFilesUnitFails(t *testing.T) {
	// The stream may look whole to the node: only the unit's exit says.
	f := newFakeSystemd(t)
	writeFiles(t, f.world(7), map[string]string{jar: "jar"})

	err := f.runner().Restore(t.Context(), runner.Spec{ID: 7}, strings.NewReader("not a backup"))

	if err == nil || !strings.Contains(err.Error(), "journal") {
		t.Errorf("Restore = %v, want the unit's failure", err)
	}
}

func TestRunnerRefusesAFilesSocketNotFromTheUnit(t *testing.T) {
	// The socket's directory belongs to the server's user, whose java may
	// put a socket of its own there.
	f := newFakeSystemd(t)
	f.pid = 1
	writeFiles(t, f.world(8), map[string]string{jar: "jar"})

	err := f.runner().Pack(t.Context(), runner.Spec{ID: 8}, io.Discard)

	if err == nil || !strings.Contains(err.Error(), "not the unit's main process") {
		t.Errorf("Pack = %v, want the refusal", err)
	}
	if got := f.callsOf("stop"); len(got) != 1 || got[0][len(got[0])-1] != "cblstk-files@8.service" {
		t.Errorf("stops = %q, want the files unit stopped, so it does not wait for the node", got)
	}
}

func TestRunnerWorldsReportAStartThatFails(t *testing.T) {
	f := newFakeSystemd(t)
	f.fail["start"] = errors.New("Access denied")

	if err := f.runner().Pack(t.Context(), runner.Spec{ID: 9}, io.Discard); err == nil || !strings.Contains(err.Error(), "Access denied") {
		t.Errorf("Pack = %v, want systemctl's error", err)
	}
}

func TestRunnerWorldsStopWhenTheContextEnds(t *testing.T) {
	f := newFakeSystemd(t)
	writeFiles(t, f.world(10), map[string]string{jar: "jar"})
	ctx, cancel := context.WithCancel(t.Context())
	// The node goes away while the backup streams in.
	w := writerFunc(func(b []byte) (int, error) { cancel(); return len(b), nil })

	err := f.runner().Pack(ctx, runner.Spec{ID: 10}, w)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("Pack = %v, want context.Canceled", err)
	}
	if got := f.callsOf("stop"); len(got) != 1 {
		t.Errorf("stops = %q, want the files unit stopped", got)
	}
}

func TestRunnerWorldsRefuseABadID(t *testing.T) {
	f := newFakeSystemd(t)
	if err := f.runner().Pack(t.Context(), runner.Spec{ID: 0}, io.Discard); !errors.Is(err, runner.ErrInvalidSpec) {
		t.Errorf("Pack = %v, want ErrInvalidSpec", err)
	}
	for _, id := range []int64{0, -1} {
		if err := f.runner().Restore(t.Context(), runner.Spec{ID: id}, strings.NewReader("")); !errors.Is(err, runner.ErrInvalidSpec) {
			t.Errorf("Restore of server %d = %v, want ErrInvalidSpec", id, err)
		}
	}
	if got := append(f.callsOf("start"), f.callsOf("show")...); len(got) != 0 {
		t.Errorf("systemctl calls = %q, want none for a bad ID", got)
	}
}

// state is unit's ActiveState.
func (f *fakeSystemd) state(unit string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u := f.units[unit]; u != nil {
		return u.active
	}
	return "inactive"
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(b []byte) (int, error) { return w(b) }

func TestWaitForEndStopsWithItsContext(t *testing.T) {
	f := newFakeSystemd(t)
	r := f.runner()
	inst, err := r.Start(t.Context(), newTemplateSpec(t, 11))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	collect(inst).waitFor(t, doneLine)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	code, err := r.waitForEnd(ctx, UnitName(11))

	if code != -1 || !errors.Is(err, context.Canceled) {
		t.Errorf("waitForEnd of a running unit = %d, %v; want -1 and context.Canceled", code, err)
	}
}

// TestRunnerRemovesAWorldThatNeverFailed checks that a unit with nothing to
// reset is no reason to keep its world, and that only that is logged.
func TestRunnerRemovesAWorldThatNeverFailed(t *testing.T) {
	for name, failing := range map[string]error{"reset": nil, "nothing to reset": errors.New("Unit not loaded")} {
		t.Run(name, func(t *testing.T) {
			f := newFakeSystemd(t)
			writeFiles(t, f.world(2), map[string]string{"world/level.dat": "level"})
			if failing != nil {
				f.fail["reset-failed"] = failing
			}
			r, log := f.runner(), &logs{}
			r.Log = log.logger()

			if err := r.Remove(t.Context(), runner.Spec{ID: 2}); err != nil {
				t.Errorf("Remove: %v", err)
			}
			if _, err := os.Lstat(f.world(2)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the world: %v, want it gone", err)
			}
			if got := strings.Contains(log.String(), "reset-failed"); got != (failing != nil) {
				t.Errorf("logs = %q after %v", log, failing)
			}
		})
	}
}
