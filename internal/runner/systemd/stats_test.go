package systemd

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseCPUStat(t *testing.T) {
	tests := []struct {
		name    string
		give    string
		want    time.Duration
		wantErr bool
	}{
		{name: "cgroup v2", give: "usage_usec 2500000\nuser_usec 2000000\nsystem_usec 500000\nnr_periods 0\n", want: 2500 * time.Millisecond},
		{name: "usage not first", give: "nr_periods 0\nusage_usec 7\n", want: 7 * time.Microsecond},
		{name: "no usage", give: "user_usec 1\n", wantErr: true},
		{name: "not a number", give: "usage_usec lots\n", wantErr: true},
		{name: "negative", give: "usage_usec -1\n", wantErr: true},
		{name: "empty", give: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseCPUStat(tt.give)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("parseCPUStat = %s, %v; want %s, error %t", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestParseStatm(t *testing.T) {
	tests := []struct {
		name    string
		give    string
		want    int64
		wantErr bool
	}{
		{name: "a process", give: "1046891 31330 7766 1 0 89263 0\n", want: 31330},
		{name: "cut short", give: "1046891\n", wantErr: true},
		{name: "just two fields", give: "1046891 31330\n", want: 31330},
		{name: "not a number", give: "1 x 3\n", wantErr: true},
		{name: "empty", give: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseStatm(tt.give)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("parseStatm = %d, %v; want %d, error %t", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

// writeGroup writes a cgroup's files into a new directory. A file whose
// text is dirText is a directory instead.
func writeGroup(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if text == dirText {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// dirText marks a directory in writeGroup's files.
const dirText = "<dir>"

// ownRSS is this process's resident memory, from its statm.
func ownRSS(t *testing.T) int64 {
	t.Helper()
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		t.Fatal(err)
	}
	pages, err := parseStatm(string(data))
	if err != nil {
		t.Fatal(err)
	}
	return pages * int64(os.Getpagesize())
}

func TestGroupMemory(t *testing.T) {
	// Without the memory controller (the Pi's kernel) there is no
	// memory.current: the group's memory is its processes' RSS. A process
	// that ended since cgroup.procs was read counts for nothing.
	self := strconv.Itoa(os.Getpid())
	gone := "2147483647"
	cpu := "usage_usec 1\n"
	tests := []struct {
		name    string
		files   map[string]string
		wantMin int64
		wantMax int64
		wantErr string
	}{
		{name: "memory.current", files: map[string]string{"cpu.stat": cpu, "memory.current": "123456789\n"}, wantMin: 123456789, wantMax: 123456789},
		{name: "no memory controller", files: map[string]string{"cpu.stat": cpu, "cgroup.procs": self + "\n" + gone + "\n"}, wantMin: 1, wantMax: 4 * ownRSS(t)},
		{name: "twice the process", files: map[string]string{"cpu.stat": cpu, "cgroup.procs": self + "\n" + self + "\n"}, wantMin: ownRSS(t), wantMax: 8 * ownRSS(t)},
		{name: "no processes", files: map[string]string{"cpu.stat": cpu, "cgroup.procs": ""}, wantErr: "no processes"},
		{name: "a bad memory.current", files: map[string]string{"cpu.stat": cpu, "memory.current": "max\n"}, wantErr: "memory.current"},
		{name: "a bad pid", files: map[string]string{"cpu.stat": cpu, "cgroup.procs": "../1\n"}, wantErr: "cgroup.procs"},
		{name: "no cpu.stat", files: map[string]string{"memory.current": "1\n"}, wantErr: "cpu.stat"},
		{name: "no group", files: nil, wantErr: "cpu.stat"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := group{dir: writeGroup(t, tt.files), started: fakeStart}
			if tt.files == nil {
				g.dir = filepath.Join(g.dir, "gone")
			}
			st, err := g.stats()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("stats = %+v, %v; want an error with %q", st, err, tt.wantErr)
				}
				return
			}
			if err != nil || st.RSSBytes < tt.wantMin || st.RSSBytes > tt.wantMax {
				t.Errorf("stats = %+v, %v; want memory from %d to %d", st, err, tt.wantMin, tt.wantMax)
			}
			if st.CPUTime != time.Microsecond || !st.StartedAt.Equal(fakeStart) {
				t.Errorf("stats = %+v; want 1µs of CPU, started at %s", st, fakeStart)
			}
		})
	}
}

func TestGroupMemoryFailures(t *testing.T) {
	// What the group's memory reads may fail in other ways than a file
	// that is not there. A hardened /proc (hidepid) can refuse another
	// user's statm; here a directory stands in for an unreadable file.
	tests := []struct {
		name  string
		files map[string]string // cgroup files
		proc  map[string]string // files under a stand-in /proc
		want  string            // in the error
	}{
		{name: "memory.current unreadable", files: map[string]string{"memory.current": dirText}, want: "is a directory"},
		{name: "no memory.current and no cgroup.procs", files: map[string]string{}, want: "cgroup.procs"},
		{name: "a bad memory.current", files: map[string]string{"memory.current": "max\n"}, want: "memory.current"},
		{name: "a bad pid", files: map[string]string{"cgroup.procs": "../1\n"}, want: "cgroup.procs"},
		{name: "no processes", files: map[string]string{"cgroup.procs": ""}, want: "no processes"},
		{name: "a statm it may not read", files: map[string]string{"cgroup.procs": "42\n"}, proc: map[string]string{"42/statm": dirText}, want: "is a directory"},
		{name: "a bad statm", files: map[string]string{"cgroup.procs": "42\n"}, proc: map[string]string{"42/statm": "1\n"}, want: "statm"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := group{dir: writeGroup(t, tt.files), proc: writeGroup(t, tt.proc)}
			mem, err := g.memory()
			if mem != 0 || err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("memory = %d, %v; want 0 and an error with %q", mem, err, tt.want)
			}
		})
	}
}

func TestParseUnixTimestamp(t *testing.T) {
	tests := []struct {
		give    string
		want    time.Time
		wantErr bool
	}{
		{give: "@1765000000", want: time.Unix(1765000000, 0)},
		{give: "1765000000", wantErr: true},
		{give: "@", wantErr: true},
		{give: "@soon", wantErr: true},
		{give: "", wantErr: true},
	}
	for _, tt := range tests {
		got, err := parseUnixTimestamp(tt.give)
		if !got.Equal(tt.want) || (err != nil) != tt.wantErr {
			t.Errorf("parseUnixTimestamp(%q) = %v, %v; want %v, error %t", tt.give, got, err, tt.want, tt.wantErr)
		}
	}
}
