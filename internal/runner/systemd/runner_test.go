package systemd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// fakeSystemd stands in for systemctl: start runs a real Supervisor, with
// fakemc, the way the unit would; stop cancels it; show and list-units
// report its state.
type fakeSystemd struct {
	t       *testing.T
	runtime string
	cgroup  string // the cgroup2 mount: each unit's group is <cgroup>/fake/<unit>

	mu     sync.Mutex
	calls  [][]string
	units  map[string]*fakeUnit
	worlds map[int64]string    // each server's world, by ID
	fail   map[string]error    // a verb that fails, alone or with its unit ("start <unit>"), with its error
	limits map[string][]string // the properties root set on each unit
	mem    string              // memory.current of each unit's group
	pid    int                 // MainPID of units that run; 0 means this process, where the supervisors run
	// startedEarlier has show report a starting unit as active, as for a
	// start that hit a unit whose old java still runs.
	startedEarlier bool

	logs logs // what its runners log
}

type fakeUnit struct {
	world  string // its StateDirectory
	active string // ActiveState
	code   string // ExecMainCode
	status int    // ExecMainStatus
	cancel context.CancelFunc
	done   chan struct{}
}

func newFakeSystemd(t *testing.T) *fakeSystemd {
	t.Helper()
	return &fakeSystemd{
		t:       t,
		runtime: socketDir(t),
		cgroup:  t.TempDir(),
		units:   map[string]*fakeUnit{},
		worlds:  map[int64]string{},
		fail:    map[string]error{},
		limits:  map[string][]string{},
		mem:     "123456789",
	}
}

// runner returns a Runner that talks to f.
func (f *fakeSystemd) runner() *Runner {
	return &Runner{
		Mode:         ModeSystem,
		Runtime:      f.runtime,
		Cgroup:       f.cgroup,
		Log:          f.logs.logger(),
		Systemctl:    f.run,
		PollInterval: 10 * time.Millisecond,
	}
}

func (f *fakeSystemd) run(ctx context.Context, args ...string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, slices.Clone(args))
	err := cmp.Or(f.fail[args[0]], f.fail[args[0]+" "+args[len(args)-1]])
	f.mu.Unlock()
	if err != nil {
		return "", err
	}
	switch args[0] {
	case "set-property":
		return "", errors.New("Access denied") // the polkit rule has no such verb
	case "reset-failed":
		f.resetFailed(args[1])
		return "", nil
	case "clean":
		return "", f.clean(args[1:])
	case "start":
		return "", f.start(ctx, args[1])
	case "stop":
		f.stop(args[len(args)-1])
		return "", nil
	case "show":
		return f.show(args[1]), nil
	case "list-units":
		return f.list(), nil
	}
	return "", fmt.Errorf("fake systemctl: unknown verb %q", args[0])
}

// start runs the unit's main process and returns once it reported
// READY=1, as systemctl start does for a Type=notify unit. A server unit
// runs a Supervisor, which waits on provision.sock for the instance to
// hand it the spec and the template; a files unit runs a FilesHelper on
// the server's world.
func (f *fakeSystemd) start(ctx context.Context, unit string) error {
	if id, ok := fakeFilesID(unit); ok {
		return f.startFiles(ctx, unit, id)
	}
	if name, ok := strings.CutPrefix(unit, limitUnitPrefix); ok {
		return f.startLimit(ctx, strings.TrimSuffix(name, unitSuffix))
	}
	id, ok := unitID(unit)
	if !ok {
		return fmt.Errorf("fake systemctl: not a server unit: %s", unit)
	}
	sockDir := filepath.Join(f.runtime, serversState, strconv.FormatInt(id, 10))
	if err := os.MkdirAll(sockDir, 0o755); err != nil {
		return err
	}
	group := filepath.Join(f.cgroup, "fake", unit)
	if err := os.MkdirAll(group, 0o755); err != nil {
		return err
	}
	for name, text := range map[string]string{
		"memory.current": f.mem + "\n",
		"cpu.stat":       "usage_usec 2500000\nuser_usec 2000000\nsystem_usec 500000\n",
	} {
		if err := os.WriteFile(filepath.Join(group, name), []byte(text), 0o644); err != nil {
			return err
		}
	}
	world := f.world(id)
	return f.launch(ctx, unit, world, func(ctx context.Context, notify string) (int, error) {
		sup := &Supervisor{
			Unit: Unit{ID: id, World: world, Runtime: sockDir, NodeUID: os.Getuid(), Notify: notify},
			Log:  slog.New(slog.DiscardHandler), KillGrace: 200 * time.Millisecond,
		}
		return sup.Run(ctx)
	})
}

// startLimit runs a limit unit: cblstk set-limit, as root, so its systemctl
// may set properties.
func (f *fakeSystemd) startLimit(ctx context.Context, name string) error {
	limit, err := ParseLimit(name)
	if err != nil {
		return err
	}
	root := &Runner{Mode: ModeSystem, Systemctl: func(_ context.Context, args ...string) (string, error) {
		if len(args) < 3 || args[0] != "set-property" || args[1] != "--runtime" {
			return "", fmt.Errorf("fake systemctl: root ran %q", args)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.limits[args[2]] = args[3:]
		return "", nil
	}}
	return root.ApplyLimit(ctx, limit)
}

// limitOf returns the properties root set on unit.
func (f *fakeSystemd) limitOf(unit string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.limits[unit]
}

// fakeFilesID reads the server ID from a files unit's name.
func fakeFilesID(unit string) (int64, bool) {
	n, ok := strings.CutPrefix(unit, filesUnitPrefix)
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(strings.TrimSuffix(n, unitSuffix), 10, 64)
	return id, err == nil
}

// startFiles runs a files unit: a FilesHelper on server id's world, which
// exits 0, or 1 when its request failed.
func (f *fakeSystemd) startFiles(ctx context.Context, unit string, id int64) error {
	sockDir := filepath.Join(f.runtime, filesRuntime, strconv.FormatInt(id, 10))
	if err := os.MkdirAll(sockDir, 0o755); err != nil {
		return err
	}
	world := f.world(id)
	return f.launch(ctx, unit, world, func(ctx context.Context, notify string) (int, error) {
		h := &FilesHelper{Unit: Unit{ID: id, World: world, Runtime: sockDir, NodeUID: os.Getuid(), Notify: notify}, Log: slog.New(slog.DiscardHandler)}
		if err := h.Run(ctx); err != nil {
			return 1, err
		}
		return 0, nil
	})
}

// world returns server id's world, the StateDirectory its units share,
// which outlives each of them.
func (f *fakeSystemd) world(id int64) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.worlds[id] == "" {
		f.worlds[id] = f.t.TempDir()
	}
	return f.worlds[id]
}

// launch runs the unit's main process, run, in the background, and returns
// once it sent READY=1 to the notify socket it was given.
func (f *fakeSystemd) launch(ctx context.Context, unit, world string, run func(ctx context.Context, notify string) (int, error)) error {
	notifyAddr := filepath.Join(f.runtime, "notify-"+unit)
	_ = os.Remove(notifyAddr)
	notifySock, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: notifyAddr, Net: "unixgram"})
	if err != nil {
		return err
	}
	defer func() { _ = notifySock.Close() }()

	runCtx, cancel := context.WithCancel(context.Background())
	u := &fakeUnit{world: world, active: "activating", cancel: cancel, done: make(chan struct{})}
	f.mu.Lock()
	f.units[unit] = u
	f.mu.Unlock()
	go func() {
		defer close(u.done)
		code, err := run(runCtx, notifyAddr)
		f.mu.Lock()
		defer f.mu.Unlock()
		u.active, u.code, u.status = "inactive", "1", code
		if code != 0 || err != nil {
			u.active = "failed"
		}
	}()
	f.t.Cleanup(func() {
		cancel()
		<-u.done
	})

	ready := make(chan error, 1)
	go func() {
		buf := make([]byte, 64)
		_ = notifySock.SetReadDeadline(time.Now().Add(waitTimeout))
		n, err := notifySock.Read(buf)
		if err == nil && string(buf[:n]) != "READY=1" {
			err = fmt.Errorf("notify %q", buf[:n])
		}
		ready <- err
	}()
	select {
	case err := <-ready:
		if err != nil {
			return err
		}
		f.mu.Lock()
		u.active = "active"
		f.mu.Unlock()
		return nil
	case <-u.done:
		return fmt.Errorf("fake systemctl: %s failed to start", unit)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fakeSystemd) stop(unit string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u := f.units[unit]; u != nil && u.active == "active" {
		u.active = "deactivating"
		u.cancel()
	}
}

func (f *fakeSystemd) resetFailed(unit string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u := f.units[unit]; u != nil && u.active == "failed" {
		u.active = "inactive"
	}
}

// clean removes a server unit's StateDirectory, the server's world. As the
// real one, it refuses a unit that is not inactive, a failed one included.
func (f *fakeSystemd) clean(args []string) error {
	if len(args) != 2 || args[0] != "--what=state" {
		return fmt.Errorf("fake systemctl: clean %q: want the state of one unit", args)
	}
	id, ok := unitID(args[1])
	if !ok {
		return fmt.Errorf("fake systemctl: not a server unit: %s", args[1])
	}
	world := f.world(id)
	f.mu.Lock()
	defer f.mu.Unlock()
	if u := f.units[args[1]]; u != nil && u.active != "inactive" {
		return fmt.Errorf("fake systemctl: %s is %s, not inactive", args[1], u.active)
	}
	return os.RemoveAll(world)
}

func (f *fakeSystemd) show(unit string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	u := f.units[unit]
	if u == nil {
		return "ActiveState=inactive\nExecMainCode=0\nExecMainStatus=0\nControlGroup=\nExecMainStartTimestamp=\n"
	}
	pid, group, started := 0, "", ""
	switch u.active {
	case "active", "activating":
		pid, group, started = cmp.Or(f.pid, os.Getpid()), "/fake/"+unit, "@"+strconv.FormatInt(fakeStart.Unix(), 10)
	}
	active := u.active
	if active == "activating" && f.startedEarlier {
		active = "active"
	}
	return fmt.Sprintf("ActiveState=%s\nExecMainCode=%s\nExecMainStatus=%d\nMainPID=%d\nControlGroup=%s\nExecMainStartTimestamp=%s\n",
		active, orZero(u.code), u.status, pid, group, started)
}

// fakeStart is when every fake unit's main process started.
var fakeStart = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

func orZero(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

func (f *fakeSystemd) list() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	type entry struct {
		Unit   string `json:"unit"`
		Load   string `json:"load"`
		Active string `json:"active"`
		Sub    string `json:"sub"`
	}
	list := []entry{{Unit: "cblstk-server@x.service", Load: "loaded", Active: "active", Sub: "running"}}
	for name, u := range f.units {
		list = append(list, entry{Unit: name, Load: "loaded", Active: u.active, Sub: "running"})
	}
	data, _ := json.Marshal(list)
	return string(data)
}

func (f *fakeSystemd) unit(name string) *fakeUnit {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.units[name]
}

// callsOf returns the calls with verb, in order.
func (f *fakeSystemd) callsOf(verb string) [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out [][]string
	for _, c := range f.calls {
		if c[0] == verb {
			out = append(out, c)
		}
	}
	return out
}

// newTemplateSpec returns a spec for server id whose template holds the jar
// and runs fakemc.
func newTemplateSpec(t *testing.T, id int64) runner.Spec {
	t.Helper()
	template := t.TempDir()
	writeFiles(t, template, map[string]string{jar: ""})
	return runner.Spec{ID: id, Dir: template, JavaPath: fakemcPath, Jar: jar, MemLimitMB: 512, Port: 25565}
}

// output collects an instance's Output.
type output struct {
	mu     sync.Mutex
	text   strings.Builder
	closed chan struct{}
}

func collect(inst runner.Instance) *output {
	o := &output{closed: make(chan struct{})}
	go func() {
		defer close(o.closed)
		for chunk := range inst.Output() {
			o.mu.Lock()
			o.text.Write(chunk)
			o.mu.Unlock()
		}
	}()
	return o
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.String()
}

func (o *output) waitFor(t *testing.T, want string) {
	t.Helper()
	waitFor(t, func() bool { return strings.Contains(o.String(), want) }, fmt.Sprintf("%q in the output %q", want, o.String()))
}

func (o *output) waitClosed(t *testing.T) {
	t.Helper()
	select {
	case <-o.closed:
	case <-time.After(waitTimeout):
		t.Fatal("Output did not close")
	}
}

func waitExit(t *testing.T, inst runner.Instance) (int, error) {
	t.Helper()
	type exit struct {
		code int
		err  error
	}
	exits := make(chan exit, 1)
	go func() {
		code, err := inst.Wait()
		exits <- exit{code, err}
	}()
	select {
	case e := <-exits:
		return e.code, e.err
	case <-time.After(waitTimeout):
		t.Fatal("Wait did not return")
		return 0, nil
	}
}

func TestRunnerLifecycle(t *testing.T) {
	f := newFakeSystemd(t)
	r := f.runner()
	spec := newTemplateSpec(t, 1)

	inst, err := r.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	out := collect(inst)
	out.waitFor(t, doneLine)

	// The template the unit got, and what systemctl was asked.
	wantTree(t, f.unit("cblstk-server@1.service").world, map[string]string{jar: "", templateMarker: ""})
	wantCalls := [][]string{
		{"start", "cblstk-limit@1-1024.service"},
		{"reset-failed", "cblstk-server@1.service"},
		{"start", "cblstk-server@1.service"},
	}
	for _, want := range wantCalls {
		if got := f.callsOf(want[0]); !slices.ContainsFunc(got, func(c []string) bool { return slices.Equal(c, want) }) {
			t.Errorf("systemctl %s calls = %q, want %q", want[0], got, want)
		}
	}

	if got, want := f.limitOf("cblstk-server@1.service"), []string{"MemoryMax=1024M", "MemorySwapMax=0"}; !slices.Equal(got, want) {
		t.Errorf("the server's unit has %q, want %q", got, want)
	}

	if err := inst.SendCommand("say hi"); err != nil {
		t.Fatalf("SendCommand: %v", err)
	}
	out.waitFor(t, "command: say hi")
	stats, err := inst.Stats()
	want := runner.Stats{RSSBytes: 123456789, CPUTime: 2500 * time.Millisecond, StartedAt: fakeStart}
	if err != nil || stats.RSSBytes != want.RSSBytes || stats.CPUTime != want.CPUTime || !stats.StartedAt.Equal(want.StartedAt) {
		t.Errorf("Stats = %+v, %v; want %+v, from the unit's cgroup", stats, err, want)
	}
	if got := f.callsOf("show"); !slices.ContainsFunc(got, func(c []string) bool { return slices.Contains(c, "--timestamp=unix") }) {
		t.Errorf("show calls = %q, want one with --timestamp=unix", got)
	}
	// The group and the start are read once; each sample reads the files.
	shows := len(f.callsOf("show"))
	if err := os.WriteFile(filepath.Join(f.cgroup, "fake", "cblstk-server@1.service", "memory.current"), []byte("5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if stats, err := inst.Stats(); err != nil || stats.RSSBytes != 5 {
		t.Errorf("second Stats = %+v, %v; want memory.current read again", stats, err)
	}
	if got := len(f.callsOf("show")); got != shows {
		t.Errorf("second Stats called systemctl show %d more times, want none", got-shows)
	}

	if err := inst.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	out.waitClosed(t)
	if code, err := waitExit(t, inst); code != 0 || err != nil {
		t.Errorf("Wait = %d, %v; want 0 and no error", code, err)
	}
	if got := f.callsOf("stop"); len(got) != 1 || !slices.Equal(got[0], []string{"stop", "--no-block", "cblstk-server@1.service"}) {
		t.Errorf("stop calls = %q, want one stop --no-block", got)
	}
	if err := inst.Stop(context.Background()); err != nil {
		t.Errorf("second Stop: %v", err)
	}
	if err := inst.SendCommand("say late"); !errors.Is(err, runner.ErrExited) {
		t.Errorf("SendCommand after the exit = %v, want ErrExited", err)
	}
	if _, err := inst.Stats(); !errors.Is(err, runner.ErrExited) {
		t.Errorf("Stats after the exit = %v, want ErrExited", err)
	}
	if logs := f.logs.String(); logs != "" {
		t.Errorf("a start and a stop that went well logged:\n%s", logs)
	}
}

func TestRunnerStartsWhenResetFailedFails(t *testing.T) {
	// A unit that never ran has nothing to reset: no reason not to start,
	// and only worth a debug line.
	f := newFakeSystemd(t)
	f.fail["reset-failed"] = errors.New("Unit cblstk-server@12.service not loaded.")
	inst, err := f.runner().Start(context.Background(), newTemplateSpec(t, 12))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	collect(inst).waitFor(t, doneLine)
	if logs := f.logs.String(); !strings.Contains(logs, "level=DEBUG msg=reset-failed") || !strings.Contains(logs, "not loaded") {
		t.Errorf("logs = %q, want reset-failed's error at debug level", logs)
	}
}

func TestRunnerStopThatSystemdRefuses(t *testing.T) {
	f := newFakeSystemd(t)
	inst, err := f.runner().Start(context.Background(), newTemplateSpec(t, 13))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	collect(inst).waitFor(t, doneLine)
	f.mu.Lock()
	f.fail["stop"] = errors.New("Access denied")
	f.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := inst.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Stop = %v, want the context's end: the unit still runs", err)
	}
	if logs := f.logs.String(); !strings.Contains(logs, "level=WARN msg=\"stop unit\"") || !strings.Contains(logs, "Access denied") {
		t.Errorf("logs = %q, want systemctl stop's error as a warning", logs)
	}
}

func TestRunnerCrash(t *testing.T) {
	t.Setenv("FAKEMC_CRASH_AFTER", "300ms")
	f := newFakeSystemd(t)
	inst, err := f.runner().Start(context.Background(), newTemplateSpec(t, 2))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	out := collect(inst)
	out.waitFor(t, "crashing")
	out.waitClosed(t)
	if code, err := waitExit(t, inst); code != 3 || err != nil {
		t.Errorf("Wait = %d, %v; want fakemc's 3", code, err)
	}
}

func TestRunnerStartThatFails(t *testing.T) {
	f := newFakeSystemd(t)
	f.fail["start cblstk-server@3.service"] = errors.New("Job for cblstk-server@3.service failed")
	inst, err := f.runner().Start(context.Background(), newTemplateSpec(t, 3))
	if err != nil {
		t.Fatalf("Start: %v (a failed start shows as an exit, not an error)", err)
	}
	out := collect(inst)
	out.waitClosed(t)
	if code, err := waitExit(t, inst); code != -1 || err == nil || !strings.Contains(err.Error(), "failed") {
		t.Errorf("Wait = %d, %v; want -1, no exit code, and the start's error", code, err)
	}
}

func TestRunnerStopWhileStarting(t *testing.T) {
	t.Setenv("FAKEMC_READY_AFTER", "1s") // the unit is up, java is not done yet
	f := newFakeSystemd(t)
	inst, err := f.runner().Start(context.Background(), newTemplateSpec(t, 8))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	out := collect(inst)
	out.waitFor(t, "Starting minecraft server")
	if err := inst.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	out.waitClosed(t)
	// A stop while starting ends in an exit, whichever code it has.
	if _, err := waitExit(t, inst); err != nil {
		t.Errorf("Wait = %v, want no error", err)
	}
}

// TestRunnerInstallsInTheUnit: the unit's own supervisor runs the installer,
// so it has the server's user and sandbox, and only on the first start.
func TestRunnerInstallsInTheUnit(t *testing.T) {
	const argsFile = "libraries/net/fake/1/unix_args.txt"
	t.Setenv("FAKEMC_INSTALLS", argsFile)
	f := newFakeSystemd(t)
	r := f.runner()
	spec := newTemplateSpec(t, 5)
	spec.ArgsFile = argsFile
	for _, wantInstall := range []bool{true, false} {
		inst, err := r.Start(t.Context(), spec)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		out := collect(inst)
		out.waitFor(t, doneLine)
		if err := inst.Stop(t.Context()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		out.waitClosed(t)
		got := out.String()
		if strings.Contains(got, "--installServer") != wantInstall || !strings.Contains(got, "@"+argsFile) {
			t.Errorf("console:\n%s\nwant the server from its args file, installed first: %t", got, wantInstall)
		}
	}
	wantTree(t, spec.Dir, map[string]string{jar: ""}) // the template gets nothing of it
}

func TestRunnerStartRefuses(t *testing.T) {
	tests := []struct {
		name    string
		change  func(*runner.Spec)
		failing string // a systemctl call that fails
		wantErr error
	}{
		{name: "no ID", change: func(s *runner.Spec) { s.ID = 0 }, wantErr: runner.ErrInvalidSpec},
		{name: "no memory", change: func(s *runner.Spec) { s.MemLimitMB = 0 }, wantErr: runner.ErrInvalidSpec},
		{name: "no java", change: func(s *runner.Spec) { s.JavaPath = "" }, wantErr: runner.ErrInvalidSpec},
		{name: "no port", change: func(s *runner.Spec) { s.Port = 0 }, wantErr: runner.ErrInvalidSpec},
		{name: "no jar in the template", change: func(s *runner.Spec) { s.Jar = "other.jar" }, wantErr: runner.ErrInvalidSpec},
		{name: "an args file outside libraries", change: func(s *runner.Spec) { s.ArgsFile = "../unix_args.txt" }, wantErr: runner.ErrInvalidSpec},
		{name: "systemd refuses the memory limit", change: func(*runner.Spec) {}, failing: "start cblstk-limit@4-1024.service"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeSystemd(t)
			if tt.failing != "" {
				f.fail[tt.failing] = errors.New("Access denied")
			}
			spec := newTemplateSpec(t, 4)
			tt.change(&spec)
			_, err := f.runner().Start(context.Background(), spec)
			if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
				t.Errorf("Start = %v, want %v", err, tt.wantErr)
			}
			if got := f.callsOf("start"); slices.ContainsFunc(got, func(c []string) bool { return c[1] == UnitName(4) }) {
				t.Errorf("the server was started: %q", got)
			}
		})
	}
}

func TestRunnerStartTakesTheSmallestHeap(t *testing.T) {
	f := newFakeSystemd(t)
	spec := newTemplateSpec(t, 14)
	spec.MemLimitMB = 1
	inst, err := f.runner().Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start with a 1 MB heap: %v", err)
	}
	collect(inst).waitFor(t, doneLine)
	if got, want := f.limitOf("cblstk-server@14.service"), []string{"MemoryMax=513M", "MemorySwapMax=0"}; !slices.Equal(got, want) {
		t.Errorf("the server's unit has %q, want %q", got, want)
	}
}

func TestRunnerStartHonoursContext(t *testing.T) {
	f := newFakeSystemd(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.runner().Start(ctx, newTemplateSpec(t, 4)); !errors.Is(err, context.Canceled) {
		t.Errorf("Start with a canceled context = %v", err)
	}
}

func TestRunnerTakesBackRunningServers(t *testing.T) {
	f := newFakeSystemd(t)
	first, err := f.runner().Start(context.Background(), newTemplateSpec(t, 5))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	firstOut := collect(first)
	firstOut.waitFor(t, doneLine)
	if err := first.SendCommand("say before"); err != nil {
		t.Fatal(err)
	}
	firstOut.waitFor(t, "command: say before")

	// cblstk stops: it lets go of the server, which keeps running.
	if err := first.(runner.Detacher).Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	firstOut.waitClosed(t)
	if code, err := waitExit(t, first); code != -1 || !errors.Is(err, runner.ErrDetached) {
		t.Errorf("Wait after Detach = %d, %v; want -1, no exit code, and ErrDetached", code, err)
	}
	if got := f.callsOf("stop"); len(got) != 0 {
		t.Errorf("Detach stopped the unit: %q", got)
	}

	// A new cblstk finds it, history included.
	adopted, err := f.runner().Running(context.Background())
	if err != nil {
		t.Fatalf("Running: %v", err)
	}
	if len(adopted) != 1 || adopted[0].ID != 5 {
		t.Fatalf("Running = %+v, want server 5 only", adopted)
	}
	inst := adopted[0].Inst
	out := collect(inst)
	out.waitFor(t, "command: say before")
	if !strings.Contains(out.String(), doneLine) {
		t.Errorf("history %q lacks the Done line", out.String())
	}
	if err := inst.SendCommand("say after"); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, "command: say after")
	if err := inst.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if code, err := waitExit(t, inst); code != 0 || err != nil {
		t.Errorf("Wait = %d, %v; want 0", code, err)
	}
}

func TestRunnerDetachAsksSystemdNothingMore(t *testing.T) {
	// cblstk is shutting down: the server it lets go of is no longer its
	// business, so it does not even ask how the unit is.
	f := newFakeSystemd(t)
	inst, err := f.runner().Start(context.Background(), newTemplateSpec(t, 15))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	out := collect(inst)
	out.waitFor(t, doneLine) // the instance only reads its console now
	f.mu.Lock()
	before := len(f.calls)
	f.mu.Unlock()

	if err := inst.(runner.Detacher).Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	out.waitClosed(t)
	if _, err := waitExit(t, inst); !errors.Is(err, runner.ErrDetached) {
		t.Errorf("Wait after Detach = %v, want ErrDetached", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if after := f.calls[before:]; len(after) != 0 {
		t.Errorf("systemctl calls after Detach: %q", after)
	}
}

func TestRunnerDetachWhileTheConsoleDoesNotAnswer(t *testing.T) {
	// The unit runs, but its supervisor does not serve the console yet:
	// cblstk shuts down while the instance waits to try again.
	f := newFakeSystemd(t)
	f.units["cblstk-server@16.service"] = &fakeUnit{active: "active", done: make(chan struct{})}
	adopted, err := f.runner().Running(context.Background())
	if err != nil || len(adopted) != 1 {
		t.Fatalf("Running = %+v, %v; want server 16", adopted, err)
	}
	inst := adopted[0].Inst
	out := collect(inst)
	waitFor(t, func() bool { return len(f.callsOf("show")) > 0 }, "the instance to find no console and ask whether the unit runs")

	if err := inst.(runner.Detacher).Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	out.waitClosed(t)
	if code, err := waitExit(t, inst); code != -1 || !errors.Is(err, runner.ErrDetached) {
		t.Errorf("Wait = %d, %v; want -1 and ErrDetached", code, err)
	}
	if logs := f.logs.String(); logs != "" {
		t.Errorf("a detach while waiting for the console logged:\n%s", logs)
	}
}

func TestRunnerWaitsThroughFailedShows(t *testing.T) {
	// The unit's console never answers, and systemctl show fails now and
	// then: a run of maxShowFailures failures in a row ends the wait.
	errShow := errors.New("Failed to connect to bus")
	fails := func(n int) []string { return slices.Repeat([]string{""}, n) }
	const ended = "ActiveState=inactive\nExecMainCode=1\nExecMainStatus=0"
	tests := []struct {
		name      string
		ends      []string // what each show of how the unit ended answers in turn; "" fails
		wantCode  int
		wantErr   error
		wantShows int
	}{
		{
			name:     "fewer failures in a row than the limit",
			ends:     slices.Concat(fails(maxShowFailures-1), []string{"ActiveState=active"}, fails(maxShowFailures-1), []string{ended}),
			wantCode: 0, wantShows: 2 * maxShowFailures,
		},
		{
			name:     "the limit in a row",
			ends:     fails(maxShowFailures),
			wantCode: -1, wantErr: errShow, wantShows: maxShowFailures,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			shows := 0
			systemctl := func(_ context.Context, args ...string) (string, error) {
				switch {
				case args[0] != "show":
					return "", fmt.Errorf("fake systemctl: unexpected %q", args)
				case !slices.Contains(args, "ExecMainCode"):
					return "", errShow // whether the unit runs, while there is no console
				}
				mu.Lock()
				defer mu.Unlock()
				shows++
				if shows > len(tt.ends) || tt.ends[shows-1] == "" {
					return "", errShow
				}
				return tt.ends[shows-1], nil
			}
			var log logs
			r := &Runner{Mode: ModeSystem, Runtime: socketDir(t), Log: log.logger(), Systemctl: systemctl, PollInterval: time.Millisecond}
			inst := r.newInstance(17, nil)
			collect(inst).waitClosed(t)
			code, err := waitExit(t, inst)
			if code != tt.wantCode || !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Errorf("Wait = %d, %v; want %d, %v", code, err, tt.wantCode, tt.wantErr)
			}
			mu.Lock()
			defer mu.Unlock()
			if shows != tt.wantShows {
				t.Errorf("%d shows of how the unit ended, want %d", shows, tt.wantShows)
			}
			if !strings.Contains(log.String(), `level=WARN msg="server unit state"`) {
				t.Errorf("logs = %q, want the failed state read as a warning", log.String())
			}
		})
	}
}

func TestRunnerRunningSkipsUnitsNotRunning(t *testing.T) {
	f := newFakeSystemd(t)
	f.units["cblstk-server@6.service"] = &fakeUnit{active: "failed", done: make(chan struct{})}
	f.units["cblstk-server@7.service"] = &fakeUnit{active: "inactive", done: make(chan struct{})}
	adopted, err := f.runner().Running(context.Background())
	if err != nil || len(adopted) != 0 {
		t.Errorf("Running = %+v, %v; want none (the list also holds cblstk-server@x)", adopted, err)
	}
}

func TestRunnerRunningReportsSystemctl(t *testing.T) {
	f := newFakeSystemd(t)
	f.fail["list-units"] = errors.New("Failed to connect to bus")
	if _, err := f.runner().Running(context.Background()); err == nil {
		t.Error("Running: no error")
	}
}

func TestRunnerReconnectsWhenDropped(t *testing.T) {
	f := newFakeSystemd(t)
	inst, err := f.runner().Start(context.Background(), newTemplateSpec(t, 9))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	out := collect(inst)
	out.waitFor(t, doneLine)

	// Another connection takes the console; the supervisor drops ours, and
	// the instance takes it back while the unit runs.
	other, err := net.Dial("unix", filepath.Join(f.runtime, serversState, "9", SocketName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	waitFor(t, func() bool {
		return inst.SendCommand("say back") == nil && strings.Contains(out.String(), "command: say back")
	},
		"the instance to reconnect and send a command")
}

func TestRunnerRefusesAProvisionSocketNotFromTheUnit(t *testing.T) {
	// The socket's directory belongs to the server's user. Only the unit's
	// main process, the supervisor, may get the template.
	f := newFakeSystemd(t)
	f.pid = 1
	inst, err := f.runner().Start(context.Background(), newTemplateSpec(t, 11))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	out := collect(inst)
	out.waitClosed(t)
	if _, err := waitExit(t, inst); err == nil || !strings.Contains(err.Error(), "not the unit's main process") {
		t.Errorf("Wait = %v, want the refusal", err)
	}
	wantTree(t, f.unit("cblstk-server@11.service").world, map[string]string{})
}

func TestRunnerProvisionsOnlyAUnitThatIsStarting(t *testing.T) {
	// A start that hits a unit that already runs finds its supervisor, the
	// main process, but what answers may be its java: the template must not
	// be sent into a server's console.
	f := newFakeSystemd(t)
	f.startedEarlier = true
	inst, err := f.runner().Start(context.Background(), newTemplateSpec(t, 12))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	collect(inst).waitClosed(t)
	if _, err := waitExit(t, inst); err == nil || !strings.Contains(err.Error(), "not activating") {
		t.Errorf("Wait = %v, want the refusal", err)
	}
	wantTree(t, f.unit("cblstk-server@12.service").world, map[string]string{})
}

func TestRunnerRefusesAConsoleNotFromTheUnit(t *testing.T) {
	// The socket's directory belongs to the server's user, who can put
	// anything there, such as a link to another server's console. Only the
	// unit's main process, the supervisor, may answer.
	f := newFakeSystemd(t)
	first, err := f.runner().Start(context.Background(), newTemplateSpec(t, 10))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	collect(first).waitFor(t, doneLine)
	if err := first.(runner.Detacher).Detach(); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.pid = 1
	f.mu.Unlock()
	adopted, err := f.runner().Running(context.Background())
	if err != nil || len(adopted) != 1 {
		t.Fatalf("Running = %+v, %v; want server 10", adopted, err)
	}
	inst := adopted[0].Inst
	out := collect(inst)
	out.waitClosed(t)
	if got := out.String(); got != "" {
		t.Errorf("output %q from a console the unit does not own", got)
	}
	if err := inst.SendCommand("say hi"); err == nil {
		t.Error("SendCommand to a console the unit does not own: no error")
	}
	// The unit itself is still managed: it stops and ends.
	if err := inst.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if code, err := waitExit(t, inst); code != 0 || err != nil {
		t.Errorf("Wait = %d, %v; want 0", code, err)
	}
}
