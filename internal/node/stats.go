package node

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/mcproto"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

const (
	// sampleEvery is how often the node samples every running server.
	sampleEvery = 10 * time.Second
	// historyLen is how many samples a run keeps: the last hour.
	historyLen = 360
)

// history is one run's samples, the last historyLen of them in a ring, and
// the CPU time of the latest, which the next one's CPU share is measured
// from.
type history struct {
	ring   [historyLen]nodeapi.Sample
	next   int // where the next sample goes
	n      int // how many the ring holds
	cpu    time.Duration
	cpuAt  time.Time
	cpuSet bool
}

func (h *history) push(s nodeapi.Sample, cpu time.Duration) {
	h.ring[h.next] = s
	h.next = (h.next + 1) % historyLen
	h.n = min(h.n+1, historyLen)
	h.cpu, h.cpuAt, h.cpuSet = cpu, s.At, true
}

// samples returns the samples, oldest first.
func (h *history) samples() []nodeapi.Sample {
	out := make([]nodeapi.Sample, 0, h.n)
	for i := range h.n {
		out = append(out, h.ring[(h.next-h.n+i+historyLen)%historyLen])
	}
	return out
}

// since returns the CPU time and the time the next sample's CPU share is
// measured from: the latest sample's, or the process's start.
func (h *history) since(st runner.Stats) (time.Duration, time.Time) {
	if h.cpuSet {
		return h.cpu, h.cpuAt
	}
	return 0, st.StartedAt
}

// cpuPercent is the share of a machine with ncpu CPUs that cpu seconds of
// CPU time took over wall: from 0 to 100.
func cpuPercent(cpu, wall time.Duration, ncpu int) float64 {
	if wall <= 0 || cpu <= 0 {
		return 0
	}
	return min(100, 100*cpu.Seconds()/(wall.Seconds()*float64(ncpu)))
}

// reading is a sample of one server, taken outside the node's lock.
type reading struct {
	srv  *server
	inst runner.Instance
	port int
	hist history // a copy, for the CPU time before
}

// sampleLoop samples every running server every interval until ctx ends.
func (n *Local) sampleLoop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			n.sample(ctx, now)
		}
	}
}

// sample reads every running server at once, its stats and its players,
// and adds a sample to its run's history. A server whose stats can't be
// read gets no sample.
func (n *Local) sample(ctx context.Context, now time.Time) {
	var wg sync.WaitGroup
	for _, r := range n.readings() {
		wg.Go(func() {
			st, err := r.inst.Stats()
			if err != nil {
				return
			}
			s := n.toSample(r.hist, st, now)
			s.Players = n.players(ctx, r.port)
			n.record(r, s, st.CPUTime)
		})
	}
	wg.Wait()
}

// readings lists the servers with a process.
func (n *Local) readings() []reading {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []reading
	for _, srv := range n.servers {
		if srv.inst != nil {
			out = append(out, reading{srv: srv, inst: srv.inst, port: srv.spec.Port, hist: srv.history})
		}
	}
	return out
}

// toSample is the sample st makes at now, its CPU share measured from the
// sample before, in h. Its players are unknown.
func (n *Local) toSample(h history, st runner.Stats, now time.Time) nodeapi.Sample {
	cpu, at := h.since(st)
	return nodeapi.Sample{At: now, RSSBytes: st.RSSBytes, CPUPercent: cpuPercent(st.CPUTime-cpu, now.Sub(at), n.cfg.numCPU)}
}

// players pings the server on loopback. A server whose port the node
// doesn't know yet, or that doesn't answer, has an unknown count.
func (n *Local) players(ctx context.Context, port int) nodeapi.Players {
	if port == 0 {
		return nodeapi.Players{}
	}
	p, err := n.cfg.ping(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nodeapi.Players{}
	}
	return nodeapi.Players{Online: p.Online, Max: p.Max, Known: true}
}

// record adds s to the server's history, unless the run it was read from
// has ended, and puts the server to sleep once nobody has been on for its
// SleepAfter, unless it has a task.
func (n *Local) record(r reading, s nodeapi.Sample, cpu time.Duration) {
	n.mu.Lock()
	defer n.mu.Unlock()
	srv := r.srv
	if srv.inst != r.inst {
		return
	}
	srv.history.push(s, cpu)
	srv.emptySince = emptySince(srv.emptySince, srv.state, s.Players, s.At)
	if srv.task == nodeapi.TaskNone && sleepDue(srv.emptySince, srv.spec.SleepAfter, s.At) {
		n.cfg.log.Info("server has had nobody on: it sleeps", "server", srv.id, "after", srv.spec.SleepAfter)
		n.stopToSleep(srv)
	}
}

// Stats returns the latest sample of a server with a process, and the
// samples of the last hour of its run. Before the first sample it reads the
// process now, without a player count.
func (n *Local) Stats(_ context.Context, id int64) (nodeapi.Stats, error) {
	n.mu.Lock()
	srv, ok := n.servers[id]
	var inst runner.Instance
	var h history
	if ok {
		inst, h = srv.inst, srv.history
	}
	n.mu.Unlock()
	switch {
	case !ok:
		return nodeapi.Stats{}, fmt.Errorf("stats of server %d: %w", id, nodeapi.ErrUnknownServer)
	case inst == nil:
		return nodeapi.Stats{}, fmt.Errorf("stats of server %d: %w", id, nodeapi.ErrNotRunning)
	}
	st, err := inst.Stats()
	if err != nil {
		return nodeapi.Stats{}, fmt.Errorf("stats of server %d: %w", id, err)
	}
	samples := h.samples()
	latest := n.toSample(h, st, time.Now())
	if len(samples) > 0 {
		latest = samples[len(samples)-1]
	}
	return nodeapi.Stats{Sample: latest, StartedAt: st.StartedAt, History: samples}, nil
}

// pingFunc asks a server at addr for its player count.
type pingFunc func(ctx context.Context, addr string) (mcproto.Players, error)
