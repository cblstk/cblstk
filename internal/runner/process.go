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
func (p *Process) Start(ctx context.Context, s Spec) (Instance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, javaPath, err := p.check(s)
	if err != nil {
		return nil, err
	}
	args := append(slices.Clone(s.JavaArgs),
		fmt.Sprintf("-Xmx%dM", s.MemLimitMB), "-jar", s.Jar, "--port", strconv.Itoa(s.Port), "nogui")
	cmd := exec.Command(javaPath, args...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}

	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("start: output pipe: %w", err)
	}
	cmd.Stdout, cmd.Stderr = outW, outW
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = outR.Close()
		_ = outW.Close()
		return nil, fmt.Errorf("start: stdin pipe: %w", err)
	}

	// Pdeathsig fires when the thread that forked the child exits, so fork
	// from a thread the runtime will not retire mid-call.
	runtime.LockOSThread()
	err = cmd.Start()
	runtime.UnlockOSThread()
	started := time.Now()
	_ = outW.Close() // the child holds its own copy
	if err != nil {
		_ = outR.Close()
		return nil, fmt.Errorf("start %s: %w", javaPath, err)
	}

	inst := &process{
		cmd:         cmd,
		stdin:       stdin,
		out:         make(chan []byte),
		Exit:        NewExit(),
		startedAt:   started,
		stopTimeout: orDefault(s.StopTimeout, DefaultStopTimeout),
		killGrace:   orDefault(p.KillGrace, DefaultKillGrace),
	}
	go inst.read(outR)
	go inst.wait()
	return inst, nil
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

// process is a running server started by Process.
type process struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	out   chan []byte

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

func (p *process) wait() {
	err := p.cmd.Wait()
	if _, isExit := errors.AsType[*exec.ExitError](err); err != nil && !isExit {
		err = fmt.Errorf("wait: %w", err)
	} else {
		err = nil
	}
	p.End(p.cmd.ProcessState.ExitCode(), err)
}

func (p *process) SendCommand(cmd string) error {
	if p.Exited() {
		return ErrExited
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if _, err := io.WriteString(p.stdin, cmd+"\n"); err != nil {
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
// It stops as soon as the process exits, and never signals a group whose
// leader is gone: its id may be another's by then.
func (p *process) escalate() {
	if err := p.SendCommand("stop"); errors.Is(err, ErrExited) {
		return
	}
	steps := []struct {
		wait time.Duration
		sig  syscall.Signal
	}{{p.stopTimeout, syscall.SIGTERM}, {p.killGrace, syscall.SIGKILL}}
	for _, step := range steps {
		select {
		case <-p.Done():
			return
		case <-time.After(step.wait):
		}
		_ = syscall.Kill(-p.cmd.Process.Pid, step.sig)
	}
}

func (p *process) Stats() (Stats, error) {
	if p.Exited() {
		return Stats{}, ErrExited
	}
	proc := filepath.Join("/proc", strconv.Itoa(p.cmd.Process.Pid))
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
