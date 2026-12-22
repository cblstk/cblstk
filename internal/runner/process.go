package runner

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const readChunk = 4096

// Process runs each server as a plain child process. It is the runner for
// development and Docker: no resource limits and no separate user.
type Process struct {
	// Root is the directory every server directory must be inside.
	Root string
	// KillGrace overrides DefaultKillGrace when set.
	KillGrace time.Duration
	// Log receives what a backup leaves out; slog's default logger if nil.
	Log *slog.Logger
}

var _ Runner = (*Process)(nil)

// Start validates s and starts the server. The process runs in its own
// process group, and the kernel kills it if the panel dies, so a dev server
// never outlives cblstk.
//
// A server with an args file whose installer has not run in its directory
// yet starts with the installer. The instance's output is then the
// installer's, followed by the server's, and an install that fails is its
// exit.
func (p *Process) Start(ctx context.Context, s Spec) (Instance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, javaPath, err := p.check(s)
	if err != nil {
		return nil, err
	}
	in, err := pendingInstall(dir, s)
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("start: output pipe: %w", err)
	}
	inst := &process{
		out:         make(chan []byte),
		Exit:        NewExit(),
		startedAt:   time.Now(),
		stopTimeout: orDefault(s.StopTimeout, DefaultStopTimeout),
		killGrace:   orDefault(p.KillGrace, DefaultKillGrace),
		installing:  in != nil,
	}
	server := command(javaPath, dir, outW, serverArgs(s))
	first := server
	if in != nil {
		first = command(javaPath, dir, outW, installerArgs(s))
	}
	if err := inst.launch(first); err != nil {
		_ = outR.Close()
		_ = outW.Close()
		return nil, err
	}
	go inst.read(outR)
	go inst.run(in, server, outW)
	return inst, nil
}

// serverArgs is java's command line for the server of s.
func serverArgs(s Spec) []string {
	from := []string{"-jar", s.Jar}
	if s.ArgsFile != "" {
		from = []string{"@" + s.ArgsFile}
	}
	return slices.Concat(s.JavaArgs, []string{maxHeap(s)}, from, []string{"--port", strconv.Itoa(s.Port), "nogui"})
}

func maxHeap(s Spec) string { return fmt.Sprintf("-Xmx%dM", s.MemLimitMB) }

// command is java with args, in dir, in its own process group and writing
// to out.
func command(javaPath, dir string, out *os.File, args []string) *exec.Cmd {
	cmd := exec.Command(javaPath, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	return cmd
}

// check validates s and returns the resolved server directory and java path.
func (p *Process) check(s Spec) (dir, javaPath string, err error) {
	if s.MemLimitMB <= 0 {
		return "", "", fmt.Errorf("%w: memory limit %d MB", ErrInvalidSpec, s.MemLimitMB)
	}
	if err := CheckPort(s.Port); err != nil {
		return "", "", err
	}
	dir, err = p.serverDir(s.Dir)
	if err != nil {
		return "", "", err
	}
	if err := CheckJar(dir, s.Jar); err != nil {
		return "", "", err
	}
	if err := CheckArgsFile(s.ArgsFile); err != nil {
		return "", "", err
	}
	if s.JavaPath == "" {
		return "", "", fmt.Errorf("%w: no java path", ErrInvalidSpec)
	}
	javaPath, err = exec.LookPath(s.JavaPath)
	if err != nil {
		return "", "", fmt.Errorf("%w: java: %w", ErrInvalidSpec, err)
	}
	return dir, javaPath, nil
}

// serverDir resolves dir, symlinks included, and requires it to be strictly
// inside the root.
func (p *Process) serverDir(dir string) (string, error) {
	if p.Root == "" {
		return "", fmt.Errorf("%w: runner has no root", ErrInvalidSpec)
	}
	root, err := realPath(p.Root)
	if err != nil {
		return "", fmt.Errorf("%w: root: %w", ErrInvalidSpec, err)
	}
	real, err := realPath(dir)
	if err != nil {
		return "", fmt.Errorf("%w: dir: %w", ErrInvalidSpec, err)
	}
	// Both paths are absolute and symlink-free, so a prefix test is exact.
	if !strings.HasPrefix(real, root+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: dir %s is not inside %s", ErrInvalidSpec, dir, p.Root)
	}
	return real, nil
}

func realPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// CheckJar requires jar to be a plain file name of a regular file in dir.
// Its errors wrap ErrInvalidSpec.
func CheckJar(dir, jar string) error {
	// Base rejects "" (it returns ".") and any path; "." and ".." fail the
	// regular-file check below.
	if filepath.Base(jar) != jar {
		return fmt.Errorf("%w: jar %q must be a file name inside the server directory", ErrInvalidSpec, jar)
	}
	info, err := os.Lstat(filepath.Join(dir, jar))
	if err != nil {
		return fmt.Errorf("%w: jar: %w", ErrInvalidSpec, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: jar %s is not a regular file", ErrInvalidSpec, jar)
	}
	return nil
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// process is a running server started by Process: one process, or its
// installer and then the server.
type process struct {
	out chan []byte

	mu         sync.Mutex // guards what follows, as the server follows its installer
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	installing bool // cmd is the installer
	stopping   bool // cmd is the last: nothing starts after it

	writeMu sync.Mutex

	Exit // how the process ended

	startedAt   time.Time
	stopTimeout time.Duration
	killGrace   time.Duration
	stopOnce    sync.Once
}

func (p *process) read(r io.ReadCloser) {
	defer close(p.out)
	defer func() { _ = r.Close() }()
	for {
		buf := make([]byte, readChunk)
		n, err := r.Read(buf)
		if n > 0 {
			p.out <- buf[:n]
		}
		if err != nil {
			return
		}
	}
}

// errStopping is why launch starts nothing once a stop was asked for.
var errStopping = errors.New("the server is stopping")

// launch starts cmd and makes it p's process, unless p is stopping.
func (p *process) launch(cmd *exec.Cmd) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopping {
		return errStopping
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("start: stdin pipe: %w", err)
	}
	// Pdeathsig fires when the thread that forked the child exits, so fork
	// from a thread the runtime will not retire mid-call.
	runtime.LockOSThread()
	err = cmd.Start()
	runtime.UnlockOSThread()
	if err != nil {
		return fmt.Errorf("start %s: %w", cmd.Path, err)
	}
	p.cmd, p.stdin = cmd, stdin
	return nil
}

// run waits for p's process, which is the installer of in unless in is nil;
// then it starts server and waits for that. out is what both write to, and
// is closed at the end.
func (p *process) run(in *install, server *exec.Cmd, out *os.File) {
	code, err := waitFor(p.current())
	if in != nil && code == 0 && err == nil {
		code, err = p.serve(in, server, out)
	}
	_ = out.Close()
	p.End(code, err)
}

// serve starts server once its installer has exited with 0, and waits for
// it. A stop that came during the install leaves nothing to start.
func (p *process) serve(in *install, server *exec.Cmd, out *os.File) (int, error) {
	if err := in.finish(); err != nil {
		_, _ = fmt.Fprintf(out, "[cblstk] %s\n", consoleText(err))
		return -1, err
	}
	p.mu.Lock()
	p.installing = false
	p.mu.Unlock()
	switch err := p.launch(server); {
	case errors.Is(err, errStopping):
		return 0, nil
	case err != nil:
		return -1, err
	}
	return waitFor(server)
}

// waitFor waits for cmd, and returns its exit code.
func waitFor(cmd *exec.Cmd) (int, error) {
	err := cmd.Wait()
	if _, isExit := errors.AsType[*exec.ExitError](err); err != nil && !isExit {
		return cmd.ProcessState.ExitCode(), fmt.Errorf("wait: %w", err)
	}
	return cmd.ProcessState.ExitCode(), nil
}

// current is the process that runs now, or ran last.
func (p *process) current() *exec.Cmd {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cmd
}

func (p *process) pid() int { return p.current().Process.Pid }

func (p *process) SendCommand(cmd string) error {
	if p.Exited() {
		return ErrExited
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	p.mu.Lock()
	stdin := p.stdin
	p.mu.Unlock()
	if _, err := io.WriteString(stdin, cmd+"\n"); err != nil {
		if p.Exited() {
			return ErrExited
		}
		return fmt.Errorf("send command: %w", err)
	}
	return nil
}

func (p *process) Output() <-chan []byte { return p.out }

func (p *process) Stop(ctx context.Context) error {
	p.stopOnce.Do(func() { go p.escalate() })
	select {
	case <-p.Done():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// escalate asks the server to stop, then signals its whole process group:
// SIGTERM once the stop timeout passes, SIGKILL once the kill grace does.
// An installer reads no commands, so it gets SIGTERM at once. It stops as
// soon as the process exits, and never signals a group whose leader is gone:
// its id may be another's by then.
func (p *process) escalate() {
	p.mu.Lock()
	p.stopping = true // from here on p's process stays the same
	installing := p.installing
	p.mu.Unlock()
	var termAfter time.Duration
	if !installing {
		if err := p.SendCommand("stop"); errors.Is(err, ErrExited) {
			return
		}
		termAfter = p.stopTimeout
	}
	steps := []struct {
		wait time.Duration
		sig  syscall.Signal
	}{{termAfter, syscall.SIGTERM}, {p.killGrace, syscall.SIGKILL}}
	for _, step := range steps {
		select {
		case <-p.Done():
			return
		case <-time.After(step.wait):
		}
		_ = syscall.Kill(-p.pid(), step.sig)
	}
}

func (p *process) Stats() (Stats, error) {
	if p.Exited() {
		return Stats{}, ErrExited
	}
	proc := filepath.Join("/proc", strconv.Itoa(p.pid()))
	status, err := os.ReadFile(filepath.Join(proc, "status"))
	if err != nil {
		return Stats{}, fmt.Errorf("stats: %w", err)
	}
	rss, err := parseVmRSS(bytes.NewReader(status))
	if err != nil {
		return Stats{}, fmt.Errorf("stats: %w", err)
	}
	stat, err := os.ReadFile(filepath.Join(proc, "stat"))
	if err != nil {
		return Stats{}, fmt.Errorf("stats: %w", err)
	}
	cpu, err := parseCPUTime(string(stat))
	if err != nil {
		return Stats{}, fmt.Errorf("stats: %w", err)
	}
	return Stats{RSSBytes: rss, CPUTime: cpu, StartedAt: p.startedAt}, nil
}

// userHZ is the kernel's USER_HZ, the unit of /proc's CPU times: 100 on
// every architecture Linux runs on today.
const userHZ = 100

// parseCPUTime reads a process's user and system time from its
// /proc/<pid>/stat line. Its name, in parentheses, may hold anything, so the
// fields are counted from the last ')': utime and stime are the 14th and
// 15th fields of the line.
func parseCPUTime(line string) (time.Duration, error) {
	end := strings.LastIndexByte(line, ')')
	if end < 0 {
		return 0, fmt.Errorf("stat %q: no process name", line)
	}
	fields := strings.Fields(line[end+1:]) // from the 3rd field, the state
	const utime, stime = 14 - 3, 15 - 3
	if len(fields) <= stime {
		return 0, fmt.Errorf("stat %q: %d fields after the name", line, len(fields))
	}
	var ticks int64
	for _, f := range fields[utime : stime+1] {
		n, err := strconv.ParseUint(f, 10, 63)
		if err != nil {
			return 0, fmt.Errorf("stat: CPU time: %w", err)
		}
		ticks += int64(n)
	}
	return time.Duration(ticks) * time.Second / userHZ, nil
}

// parseVmRSS reads the VmRSS line of a /proc/<pid>/status file, in bytes.
func parseVmRSS(r io.Reader) (int64, error) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		value, ok := strings.CutPrefix(sc.Text(), "VmRSS:")
		if !ok {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) != 2 || fields[1] != "kB" {
			return 0, fmt.Errorf("unexpected VmRSS line %q", sc.Text())
		}
		kb, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("VmRSS: %w", err)
		}
		return kb * 1024, nil
	}
	if err := sc.Err(); err != nil {
		return 0, err
	}
	return 0, errors.New("no VmRSS line")
}
