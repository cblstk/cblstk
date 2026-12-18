package node

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/mcproto"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

func TestCPUPercent(t *testing.T) {
	tests := []struct {
		name string
		cpu  time.Duration
		wall time.Duration
		ncpu int
		want float64
	}{
		{name: "a quarter of one CPU", cpu: 2500 * time.Millisecond, wall: 10 * time.Second, ncpu: 1, want: 25},
		{name: "spread over four", cpu: 2500 * time.Millisecond, wall: 10 * time.Second, ncpu: 4, want: 6.25},
		{name: "every CPU", cpu: 40 * time.Second, wall: 10 * time.Second, ncpu: 4, want: 100},
		{name: "idle", cpu: 0, wall: 10 * time.Second, ncpu: 4, want: 0},
		{name: "a nanosecond of each", cpu: time.Nanosecond, wall: time.Nanosecond, ncpu: 1, want: 100},
		{name: "no time passed", cpu: time.Second, wall: 0, ncpu: 4, want: 0},
		{name: "a clock that went back", cpu: time.Second, wall: -time.Second, ncpu: 4, want: 0},
		{name: "more than the machine, from jitter", cpu: 41 * time.Second, wall: 10 * time.Second, ncpu: 4, want: 100},
		{name: "a CPU time that went back", cpu: -time.Second, wall: 10 * time.Second, ncpu: 4, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cpuPercent(tt.cpu, tt.wall, tt.ncpu); math.Abs(got-tt.want) > 1e-9 {
				t.Errorf("cpuPercent(%s, %s, %d) = %g, want %g", tt.cpu, tt.wall, tt.ncpu, got, tt.want)
			}
		})
	}
}

// pinger is a ping that answers with players, or fails when they are nil,
// and records the addresses it was sent to.
type pinger struct {
	mu      sync.Mutex
	players *mcproto.Players
	addrs   []string
}

func (p *pinger) ping(_ context.Context, addr string) (mcproto.Players, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.addrs = append(p.addrs, addr)
	if p.players == nil {
		return mcproto.Players{}, errors.New("no answer")
	}
	return *p.players, nil
}

var t0 = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

func TestSampleKeepsTheLastHour(t *testing.T) {
	p := &pinger{players: &mcproto.Players{Online: 3, Max: 20}}
	n, r, events := newTestNodeWith(t, config{numCPU: 2, ping: p.ping})
	ctx := context.Background()
	inst := startRunning(t, n, r, events, 7)

	// Every 10 s the server used 1 s of CPU: 5% of two CPUs. It started
	// 10 s before the first sample.
	const samples = historyLen + 10
	for i := range samples {
		inst.setStats(runner.Stats{RSSBytes: int64(1000 + i), CPUTime: time.Duration(i+1) * time.Second, StartedAt: t0})
		n.sample(ctx, t0.Add(time.Duration(i+1)*10*time.Second))
	}
	st, err := n.Stats(ctx, 7)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if len(st.History) != historyLen {
		t.Fatalf("History has %d samples, want the last hour's %d", len(st.History), historyLen)
	}
	first, last := st.History[0], st.History[historyLen-1]
	if want := t0.Add(11 * 10 * time.Second); !first.At.Equal(want) || first.RSSBytes != 1010 {
		t.Errorf("oldest sample = %+v, want the 11th, at %s", first, want)
	}
	wantLast := nodeapi.Sample{At: t0.Add(samples * 10 * time.Second), RSSBytes: 1000 + samples - 1, CPUPercent: 5, Players: nodeapi.Players{Online: 3, Max: 20, Known: true}}
	if last != wantLast || st.Sample != wantLast {
		t.Errorf("latest sample = %+v and %+v, want %+v", last, st.Sample, wantLast)
	}
	if !st.StartedAt.Equal(t0) {
		t.Errorf("StartedAt = %s, want %s", st.StartedAt, t0)
	}
	for i, s := range st.History {
		if s.CPUPercent != 5 {
			t.Fatalf("sample %d: CPU %g%%, want 5%%", i, s.CPUPercent)
		}
	}
	if p.addrs[0] != "127.0.0.1:25565" {
		t.Errorf("pinged %q, want the server's port on loopback", p.addrs[0])
	}
}

func TestSamplePlayersUnknown(t *testing.T) {
	p := &pinger{}
	n, r, events := newTestNodeWith(t, config{numCPU: 1, ping: p.ping})
	ctx := context.Background()
	startRunning(t, n, r, events, 7)
	n.sample(ctx, t0)
	st, err := n.Stats(ctx, 7)
	if err != nil || len(st.History) != 1 || st.Players.Known || st.RSSBytes != 42 {
		t.Errorf("Stats = %+v, %v; want one sample, its memory, players unknown", st, err)
	}
}

func TestSampleSkipsWhatItCannotRead(t *testing.T) {
	p := &pinger{players: &mcproto.Players{Online: 1, Max: 20}}
	n, r, events := newTestNodeWith(t, config{numCPU: 1, ping: p.ping})
	ctx := context.Background()
	inst := startRunning(t, n, r, events, 7)
	inst.fail(errors.New("cgroup gone"))
	n.sample(ctx, t0)
	inst.fail(nil)
	if st, err := n.Stats(ctx, 7); err != nil || len(st.History) != 0 {
		t.Errorf("Stats = %+v, %v; want no sample from a failed reading", st, err)
	}
	if len(p.addrs) != 0 {
		t.Errorf("pinged %q for a server whose stats failed", p.addrs)
	}
}

func TestStatsBeforeTheFirstSample(t *testing.T) {
	// Up to 10 s after a start there is no sample yet: Stats reads the
	// process, with the CPU since its start, and no player count.
	p := &pinger{players: &mcproto.Players{Online: 1, Max: 20}}
	n, r, events := newTestNodeWith(t, config{numCPU: 1, ping: p.ping})
	inst := startRunning(t, n, r, events, 7)
	started := time.Now().Add(-10 * time.Second)
	inst.setStats(runner.Stats{RSSBytes: 99, CPUTime: time.Second, StartedAt: started})
	st, err := n.Stats(context.Background(), 7)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if st.RSSBytes != 99 || len(st.History) != 0 || st.Players.Known || !st.StartedAt.Equal(started) {
		t.Errorf("Stats = %+v; want the process's memory and start, no history, players unknown", st)
	}
	if st.CPUPercent < 9 || st.CPUPercent > 10 {
		t.Errorf("CPU = %g%%, want about 10%%: 1 s in the 10 s since the start", st.CPUPercent)
	}
}

func TestSampleStartsOverWithEachRun(t *testing.T) {
	n, r, events := newTestNode(t)
	ctx := context.Background()
	inst := startRunning(t, n, r, events, 7)
	n.sample(ctx, t0)
	if err := n.StopServer(ctx, 7); err != nil {
		t.Fatal(err)
	}
	inst.exit(0, nil)
	wantEvent(t, events, 7, nodeapi.StateRunning, nodeapi.StateStopping)
	wantEvent(t, events, 7, nodeapi.StateStopping, nodeapi.StateStopped)
	n.sample(ctx, t0.Add(10*time.Second)) // nothing runs
	startRunning(t, n, r, events, 7)
	if st, err := n.Stats(ctx, 7); err != nil || len(st.History) != 0 {
		t.Errorf("Stats after a restart = %+v, %v; want no samples of the run before", st, err)
	}
}

func TestSamplerRunsOnItsOwn(t *testing.T) {
	// Any interval runs the sampler, the shortest there is included.
	n, r, events := newTestNodeWith(t, config{numCPU: 1, ping: noPing, sampleEvery: time.Nanosecond})
	inst := startRunning(t, n, r, events, 7)
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err := n.Stats(context.Background(), 7)
		if err == nil && len(st.History) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Stats = %+v, %v; want samples taken on their own", st, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	inst.exit(0, nil)
	if err := n.Shutdown(context.Background()); err != nil {
		t.Errorf("Shutdown: %v", err)
	}
}

func TestStatsAfterTheFirstSample(t *testing.T) {
	// Once there is a sample, Stats answers with the latest, not a fresh
	// read of the process.
	n, r, events := newTestNodeWith(t, config{numCPU: 1, ping: noPing})
	inst := startRunning(t, n, r, events, 7)
	inst.setStats(runner.Stats{RSSBytes: 99, StartedAt: time.Now()})
	n.sample(t.Context(), time.Now())
	inst.setStats(runner.Stats{RSSBytes: 5, StartedAt: time.Now()})

	st, err := n.Stats(t.Context(), 7)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if st.RSSBytes != 99 || len(st.History) != 1 {
		t.Errorf("Stats = %+v; want the one sample, 99 bytes", st)
	}
}
