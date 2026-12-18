package systemd

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// defaultCgroup is where the cgroup2 hierarchy is mounted.
const defaultCgroup = "/sys/fs/cgroup"

// group is a running unit's control group, read for its stats. Its files
// are world-readable, so the node reads them as itself.
type group struct {
	dir     string // the group's directory under the cgroup2 mount
	started time.Time
	proc    string // where procfs is mounted: /proc, or a stand-in
}

// stats reads the group's CPU time and memory.
func (g group) stats() (runner.Stats, error) {
	cpuStat, err := os.ReadFile(filepath.Join(g.dir, "cpu.stat"))
	if err != nil {
		return runner.Stats{}, err
	}
	cpu, err := parseCPUStat(string(cpuStat))
	if err != nil {
		return runner.Stats{}, err
	}
	mem, err := g.memory()
	if err != nil {
		return runner.Stats{}, err
	}
	return runner.Stats{RSSBytes: mem, CPUTime: cpu, StartedAt: g.started}, nil
}

// memory is the group's memory.current or, on a kernel without the memory
// controller (such as a Raspberry Pi's), the sum of its processes' RSS.
func (g group) memory() (int64, error) {
	current, err := os.ReadFile(filepath.Join(g.dir, "memory.current"))
	if errors.Is(err, fs.ErrNotExist) {
		return g.processMemory()
	}
	if err != nil {
		return 0, err
	}
	mem, err := strconv.ParseInt(strings.TrimSpace(string(current)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("memory.current: %w", err)
	}
	return mem, nil
}

// processMemory sums the RSS of the group's processes. A process that has
// ended since cgroup.procs was read counts for nothing.
func (g group) processMemory() (int64, error) {
	procs, err := os.ReadFile(filepath.Join(g.dir, "cgroup.procs"))
	if err != nil {
		return 0, err
	}
	var pages int64
	pids := strings.Fields(string(procs))
	for _, pid := range pids {
		if _, err := strconv.ParseUint(pid, 10, 31); err != nil {
			return 0, fmt.Errorf("cgroup.procs: %w", err)
		}
		statm, err := os.ReadFile(filepath.Join(cmp.Or(g.proc, "/proc"), pid, "statm"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		n, err := parseStatm(string(statm))
		if err != nil {
			return 0, err
		}
		pages += n
	}
	if len(pids) == 0 {
		return 0, errors.New("cgroup.procs: no processes")
	}
	return pages * int64(os.Getpagesize()), nil
}

// parseCPUStat reads usage_usec, the group's CPU time, from its cpu.stat.
// cgroup2 keeps it whether or not the cpu controller is on.
func parseCPUStat(text string) (time.Duration, error) {
	for line := range strings.Lines(text) {
		value, ok := strings.CutPrefix(line, "usage_usec ")
		if !ok {
			continue
		}
		usec, err := strconv.ParseUint(strings.TrimSpace(value), 10, 63)
		if err != nil {
			return 0, fmt.Errorf("cpu.stat: %w", err)
		}
		return time.Duration(usec) * time.Microsecond, nil
	}
	return 0, errors.New("cpu.stat: no usage_usec")
}

// parseStatm reads a process's resident pages, the second field of its
// /proc/<pid>/statm.
func parseStatm(text string) (int64, error) {
	fields := strings.Fields(text)
	if len(fields) < 2 {
		return 0, fmt.Errorf("statm %q: too few fields", text)
	}
	pages, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("statm: %w", err)
	}
	return pages, nil
}

// parseUnixTimestamp reads a timestamp as systemctl show --timestamp=unix
// prints it: @ and the seconds since the epoch.
func parseUnixTimestamp(text string) (time.Time, error) {
	secs, ok := strings.CutPrefix(text, "@")
	n, err := strconv.ParseInt(secs, 10, 64)
	if !ok || err != nil {
		return time.Time{}, fmt.Errorf("timestamp %q is not @<seconds>", text)
	}
	return time.Unix(n, 0), nil
}
