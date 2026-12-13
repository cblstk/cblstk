package runner

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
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
		fmt.Sprintf("-Xmx%dM", s.MemLimitMB), "-jar", s.Jar, "nogui")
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
	_ = outW.Close() // the child holds its own copy
	if err != nil {
		_ = outR.Close()
		return nil, fmt.Errorf("start %s: %w", javaPath, err)
	}

	inst := &process{
		cmd:         cmd,
		stdin:       stdin,
		out:         make(chan []byte),
		done:        make(chan struct{}),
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

	done     chan struct{} // closed when the process has exited
	exitCode int           // valid once done is closed
	waitErr  error         // valid once done is closed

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
	p.exitCode = p.cmd.ProcessState.ExitCode()
	if _, isExit := errors.AsType[*exec.ExitError](err); err != nil && !isExit {
		p.waitErr = fmt.Errorf("wait: %w", err)
	}
	close(p.done)
}

func (p *process) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *process) SendCommand(cmd string) error {
	if p.exited() {
		return ErrExited
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if _, err := io.WriteString(p.stdin, cmd+"\n"); err != nil {
		if p.exited() {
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
	case <-p.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// escalate asks the server to stop, then signals its whole process group.
func (p *process) escalate() {
	if err := p.SendCommand("stop"); errors.Is(err, ErrExited) {
		return
	}
	if p.exitsWithin(p.stopTimeout) {
		return
	}
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
	if p.exitsWithin(p.killGrace) {
		return
	}
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
}

func (p *process) exitsWithin(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-p.done:
		return true
	case <-t.C:
		return false
	}
}

func (p *process) Wait() (int, error) {
	<-p.done
	return p.exitCode, p.waitErr
}

func (p *process) Stats() (Stats, error) {
	if p.exited() {
		return Stats{}, ErrExited
	}
	f, err := os.Open(filepath.Join("/proc", strconv.Itoa(p.cmd.Process.Pid), "status"))
	if err != nil {
		return Stats{}, fmt.Errorf("stats: %w", err)
	}
	defer func() { _ = f.Close() }()
	rss, err := parseVmRSS(f)
	if err != nil {
		return Stats{}, fmt.Errorf("stats: %w", err)
	}
	return Stats{RSSBytes: rss}, nil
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
