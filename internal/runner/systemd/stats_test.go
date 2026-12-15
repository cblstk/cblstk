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

// writeGroup writes a cgroup's files into a new directory.
func writeGroup(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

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
