package node

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/mcproto"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

func TestEmptySince(t *testing.T) {
	empty := nodeapi.Players{Online: 0, Max: 20, Known: true}
	tests := []struct {
		name      string
		giveSince time.Time
		giveState nodeapi.State
		givePlay  nodeapi.Players
		want      time.Time
	}{
		{name: "the first empty sample", giveState: nodeapi.StateRunning, givePlay: empty, want: t0},
		{name: "still empty", giveSince: t0.Add(-time.Minute), giveState: nodeapi.StateRunning, givePlay: empty, want: t0.Add(-time.Minute)},
		{name: "someone joined", giveSince: t0.Add(-time.Minute), giveState: nodeapi.StateRunning, givePlay: nodeapi.Players{Online: 1, Max: 20, Known: true}},
		{name: "the count is unknown", giveSince: t0.Add(-time.Minute), giveState: nodeapi.StateRunning, givePlay: nodeapi.Players{}},
		{name: "still starting", giveSince: t0.Add(-time.Minute), giveState: nodeapi.StateStarting, givePlay: empty},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := emptySince(tt.giveSince, tt.giveState, tt.givePlay, t0); !got.Equal(tt.want) {
				t.Errorf("emptySince = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestSleepDue(t *testing.T) {
	tests := []struct {
		name      string
		giveSince time.Time
		giveAfter time.Duration
		want      bool
	}{
		{name: "empty long enough", giveSince: t0.Add(-time.Minute), giveAfter: time.Minute, want: true},
		{name: "empty longer", giveSince: t0.Add(-time.Hour), giveAfter: time.Minute, want: true},
		{name: "not yet", giveSince: t0.Add(-59 * time.Second), giveAfter: time.Minute, want: false},
		{name: "not empty", giveAfter: time.Minute, want: false},
		{name: "sleep is off", giveSince: t0.Add(-time.Hour), giveAfter: 0, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sleepDue(tt.giveSince, tt.giveAfter, t0); got != tt.want {
				t.Errorf("sleepDue(%s, %s) = %t, want %t", t0.Sub(tt.giveSince), tt.giveAfter, got, tt.want)
			}
		})
	}
}

// ports binds the sleeping listeners on loopback, on any free port, and
// records the ports the node asked for.
type ports struct {
	mu     sync.Mutex
	err    error // returned instead of a listener when set
	broken bool  // hand out listeners whose Accept fails
	asked  []int
	lns    []net.Listener
}

func (p *ports) listen(port int) (net.Listener, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, port)
	if p.err != nil {
		return nil, p.err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p.lns = append(p.lns, ln)
	if p.broken {
		return brokenListener{ln}, nil
	}
	return ln, nil
}

func (p *ports) setErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.err = err
}

// addr is the address of the latest listener.
func (p *ports) addr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lns[len(p.lns)-1].Addr().String()
}

func (p *ports) askedFor() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asked)
}

func (p *ports) closeAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ln := range p.lns {
		_ = ln.Close()
	}
}

// brokenListener fails every Accept, as one out of file descriptors does.
type brokenListener struct{ net.Listener }

func (brokenListener) Accept() (net.Conn, error) { return nil, errors.New("too many open files") }

// newSleepyNode is a node whose servers ping with no players online, and
// whose sleeping listeners p binds.
func newSleepyNode(t *testing.T) (*Local, *fakeRunner, <-chan nodeapi.StateEvent, *ports) {
	t.Helper()
	p := &ports{}
	ping := &pinger{players: &mcproto.Players{Online: 0, Max: 20}}
	n, r, events := newTestNodeWith(t, config{numCPU: 1, ping: ping.ping, listen: p.listen})
	t.Cleanup(p.closeAll)
	return n, r, events, p
}

// sleepyServer is server id, put to sleep after a minute with nobody on.
func sleepyServer(id int64) nodeapi.Server {
	s := testServer(id)
	s.SleepAfter = time.Minute
	return s
}

// join logs in to addr as a player would, and returns the reason it was
// disconnected with.
func join(t *testing.T, addr string) string {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	hello := mcproto.AppendPacket(nil, mcproto.Handshake{Protocol: 769, Host: "localhost", Port: 25565, Next: 2}.Packet())
	login := append(mcproto.AppendString(nil, "steve"), make([]byte, 16)...) // the name, then a UUID
	hello = mcproto.AppendPacket(hello, mcproto.Packet{ID: 0, Data: login})
	if _, err := conn.Write(hello); err != nil {
		t.Fatalf("join: %v", err)
	}
	p, err := mcproto.ReadPacket(conn, 1<<16)
	if err != nil {
		t.Fatalf("join: disconnect: %v", err)
	}
	raw, err := mcproto.ReadString(bytes.NewReader(p.Data), 1<<16)
	if err != nil {
		t.Fatalf("join: reason: %v", err)
	}
	var reason string
	if err := json.Unmarshal([]byte(raw), &reason); err != nil {
		t.Fatalf("join: reason %q: %v", raw, err)
	}
	return reason
}

// wantNoListener checks that nothing listens on addr any more.
func wantNoListener(t *testing.T, addr string) {
	t.Helper()
	if conn, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		_ = conn.Close()
		t.Errorf("%s still listens, want the port let go", addr)
	}
}

// putToSleep puts stopped server id to sleep and returns its listener's
// address.
func putToSleep(t *testing.T, n *Local, events <-chan nodeapi.StateEvent, p *ports, id int64) string {
	t.Helper()
	if err := n.SleepServer(t.Context(), sleepyServer(id)); err != nil {
		t.Fatalf("SleepServer: %v", err)
	}
	wantEvent(t, events, id, nodeapi.StateStopped, nodeapi.StateSleeping)
	return p.addr()
}

func TestAnEmptyServerFallsAsleepAndAJoinWakesIt(t *testing.T) {
	n, r, events, p := newSleepyNode(t)
	ctx := t.Context()
	s := sleepyServer(7)
	if err := n.StartServer(ctx, s); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 7, nodeapi.StateStopped, nodeapi.StateStarting)
	inst := r.last()
	inst.emit(doneLine)
	wantEvent(t, events, 7, nodeapi.StateStarting, nodeapi.StateRunning)

	n.sample(ctx, t0) // empty from here
	n.sample(ctx, t0.Add(50*time.Second))
	wantState(t, n, 7, nodeapi.StateRunning)
	n.sample(ctx, t0.Add(time.Minute))
	wantEvent(t, events, 7, nodeapi.StateRunning, nodeapi.StateStopping)
	<-inst.stopped
	inst.exit(0, nil)
	wantEvent(t, events, 7, nodeapi.StateStopping, nodeapi.StateStopped)
	wantEvent(t, events, 7, nodeapi.StateStopped, nodeapi.StateSleeping)
	if got := p.askedFor(); !slices.Equal(got, []int{25565}) {
		t.Errorf("listened on %v, want the server's port", got)
	}

	addr := p.addr()
	if players, err := mcproto.Ping(ctx, addr); err != nil || players != (mcproto.Players{}) {
		t.Errorf("a status ping while it sleeps = %+v, %v; want an answer with nobody on", players, err)
	}
	if reason := join(t, addr); !strings.HasPrefix(reason, "Waking the server up") {
		t.Errorf("a join got %q, want the waking message", reason)
	}
	wantEvent(t, events, 7, nodeapi.StateSleeping, nodeapi.StateStarting)
	r.mu.Lock()
	spec := r.specs[len(r.specs)-1]
	r.mu.Unlock()
	if spec.ID != 7 || spec.Port != 25565 || spec.Dir != "/srv/mc" {
		t.Errorf("woke with %+v, want the server's own spec", spec)
	}
	wantNoListener(t, addr)

	// Awake, it stops by itself (someone typed stop in its console): that
	// is a stop, not another sleep.
	woken := r.last()
	woken.emit(doneLine)
	wantEvent(t, events, 7, nodeapi.StateStarting, nodeapi.StateRunning)
	woken.exit(0, nil)
	wantEvent(t, events, 7, nodeapi.StateRunning, nodeapi.StateStopped)
	wantState(t, n, 7, nodeapi.StateStopped)
}

func TestUnknownPlayersNeverPutAServerToSleep(t *testing.T) {
	p := &ports{}
	n, r, events := newTestNodeWith(t, config{numCPU: 1, ping: noPing, listen: p.listen})
	ctx := t.Context()
	if err := n.StartServer(ctx, sleepyServer(7)); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 7, nodeapi.StateStopped, nodeapi.StateStarting)
	r.last().emit(doneLine)
	wantEvent(t, events, 7, nodeapi.StateStarting, nodeapi.StateRunning)
	for i := range 30 {
		n.sample(ctx, t0.Add(time.Duration(i)*10*time.Second))
	}
	wantState(t, n, 7, nodeapi.StateRunning)
}

func TestAServerWithATaskDoesNotSleepUntilItEnds(t *testing.T) {
	n, r, events, _ := newSleepyNode(t)
	ctx := t.Context()
	r.setWorld("world", nil)
	if err := n.StartServer(ctx, sleepyServer(7)); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 7, nodeapi.StateStopped, nodeapi.StateStarting)
	inst := r.last()
	inst.emit(doneLine)
	wantEvent(t, events, 7, nodeapi.StateStarting, nodeapi.StateRunning)
	release := r.holdWorlds()
	if err := n.Backup(ctx, sleepyServer(7), nodeapi.BackupManual); err != nil {
		t.Fatal(err)
	}
	saveWorld(t, inst)

	n.sample(ctx, t0)
	n.sample(ctx, t0.Add(time.Hour))
	wantState(t, n, 7, nodeapi.StateRunning)
	release()
	waitTask(t, n, 7)
	n.sample(ctx, t0.Add(time.Hour+10*time.Second))
	wantEvent(t, events, 7, nodeapi.StateRunning, nodeapi.StateStopping)
}

func TestSleepServer(t *testing.T) {
	n, r, events, p := newSleepyNode(t)
	ctx := t.Context()

	addr := putToSleep(t, n, events, p, 3)
	wantState(t, n, 3, nodeapi.StateSleeping)
	if err := n.SleepServer(ctx, sleepyServer(3)); err != nil {
		t.Errorf("SleepServer of a sleeping server: %v, want nil", err)
	}
	if got := p.askedFor(); len(got) != 1 {
		t.Errorf("listened %d times, want once", len(got))
	}

	// Stop means off: the port is let go.
	if err := n.StopServer(ctx, 3); err != nil {
		t.Fatalf("StopServer of a sleeping server: %v", err)
	}
	wantEvent(t, events, 3, nodeapi.StateSleeping, nodeapi.StateStopped)
	wantNoListener(t, addr)

	// A running server stops, then sleeps.
	inst := startRunning(t, n, r, events, 3)
	if err := n.SleepServer(ctx, sleepyServer(3)); err != nil {
		t.Fatalf("SleepServer of a running server: %v", err)
	}
	wantEvent(t, events, 3, nodeapi.StateRunning, nodeapi.StateStopping)
	<-inst.stopped
	inst.exit(0, nil)
	wantEvent(t, events, 3, nodeapi.StateStopping, nodeapi.StateStopped)
	wantEvent(t, events, 3, nodeapi.StateStopped, nodeapi.StateSleeping)

	// A crashed one does not: it needs looking at.
	if err := n.StopServer(ctx, 3); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 3, nodeapi.StateSleeping, nodeapi.StateStopped)
	inst = startRunning(t, n, r, events, 3)
	inst.exit(1, nil)
	wantEvent(t, events, 3, nodeapi.StateRunning, nodeapi.StateCrashed)
	if err := n.SleepServer(ctx, sleepyServer(3)); !errors.Is(err, nodeapi.ErrInvalidTransition) {
		t.Errorf("SleepServer of a crashed server: %v, want ErrInvalidTransition", err)
	}
}

func TestSleepServerWhileStopping(t *testing.T) {
	n, r, events, _ := newSleepyNode(t)
	inst := startRunning(t, n, r, events, 3)
	if err := n.StopServer(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 3, nodeapi.StateRunning, nodeapi.StateStopping)
	if err := n.SleepServer(t.Context(), sleepyServer(3)); err != nil {
		t.Fatalf("SleepServer while stopping: %v", err)
	}
	inst.exit(0, nil)
	wantEvent(t, events, 3, nodeapi.StateStopping, nodeapi.StateStopped)
	wantEvent(t, events, 3, nodeapi.StateStopped, nodeapi.StateSleeping)
}

func TestSleepServerRefusesABusyServerAndAClosedNode(t *testing.T) {
	n, r, events, _ := newSleepyNode(t)
	ctx := t.Context()
	r.setWorld("world", nil)
	inst := startRunning(t, n, r, events, 3)
	release := r.holdWorlds()
	if err := n.Backup(ctx, sleepyServer(3), nodeapi.BackupManual); err != nil {
		t.Fatal(err)
	}
	if err := n.SleepServer(ctx, sleepyServer(3)); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("SleepServer during a backup: %v, want ErrBusy", err)
	}
	saveWorld(t, inst)
	release()
	waitTask(t, n, 3)
	inst.exit(0, nil)
	wantEvent(t, events, 3, nodeapi.StateRunning, nodeapi.StateStopped)

	if err := n.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := n.SleepServer(ctx, sleepyServer(3)); !errors.Is(err, ErrClosed) {
		t.Errorf("SleepServer after shutdown: %v, want ErrClosed", err)
	}
}

func TestStopMeansOffEvenOnTheWayToSleep(t *testing.T) {
	n, r, events, p := newSleepyNode(t)
	inst := startRunning(t, n, r, events, 3)
	if err := n.SleepServer(t.Context(), sleepyServer(3)); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 3, nodeapi.StateRunning, nodeapi.StateStopping)
	if err := n.StopServer(t.Context(), 3); err != nil {
		t.Fatalf("StopServer on the way to sleep: %v", err)
	}
	inst.exit(0, nil)
	wantEvent(t, events, 3, nodeapi.StateStopping, nodeapi.StateStopped)
	wantState(t, n, 3, nodeapi.StateStopped)
	if got := p.askedFor(); len(got) != 0 {
		t.Errorf("listened on %v, want the server off", got)
	}
}

func TestAServerThatCannotListenStaysStopped(t *testing.T) {
	n, r, events, p := newSleepyNode(t)
	ctx := t.Context()
	errInUse := errors.New("address already in use")
	p.setErr(errInUse)

	if err := n.SleepServer(ctx, sleepyServer(3)); !errors.Is(err, errInUse) {
		t.Errorf("SleepServer with its port taken: %v, want the listen error", err)
	}
	if list, _ := n.ListServers(ctx); len(list) != 0 {
		t.Errorf("listed %+v, want a server that never slept left unknown", list)
	}

	inst := startRunning(t, n, r, events, 4)
	if err := n.SleepServer(ctx, sleepyServer(4)); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 4, nodeapi.StateRunning, nodeapi.StateStopping)
	inst.exit(0, nil)
	wantEvent(t, events, 4, nodeapi.StateStopping, nodeapi.StateStopped)
	wantState(t, n, 4, nodeapi.StateStopped)

	noPort := sleepyServer(5)
	noPort.Port = 0
	p.setErr(nil)
	if err := n.SleepServer(ctx, noPort); err == nil {
		t.Error("SleepServer of a server with no port: nil, want an error")
	}
	if got := p.askedFor(); slices.Contains(got, 0) {
		t.Errorf("listened on %v, want no port 0: that is any port", got)
	}
}

func TestAListenerThatFailsStopsTheServer(t *testing.T) {
	n, _, events, p := newSleepyNode(t)
	p.broken = true
	if err := n.SleepServer(t.Context(), sleepyServer(3)); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 3, nodeapi.StateStopped, nodeapi.StateSleeping)
	wantEvent(t, events, 3, nodeapi.StateSleeping, nodeapi.StateStopped)
}

func TestStartWakesASleepingServer(t *testing.T) {
	n, r, events, p := newSleepyNode(t)
	addr := putToSleep(t, n, events, p, 3)
	if err := n.StartServer(t.Context(), sleepyServer(3)); err != nil {
		t.Fatalf("StartServer of a sleeping server: %v", err)
	}
	wantEvent(t, events, 3, nodeapi.StateSleeping, nodeapi.StateStarting)
	wantNoListener(t, addr)
	r.last().emit(doneLine)
	wantEvent(t, events, 3, nodeapi.StateStarting, nodeapi.StateRunning)
}

func TestAWakeThatFailsGoesBackToSleep(t *testing.T) {
	n, r, events, p := newSleepyNode(t)
	addr := putToSleep(t, n, events, p, 3)
	errBoom := errors.New("boom")
	r.setErr(errBoom)
	if err := n.StartServer(t.Context(), sleepyServer(3)); !errors.Is(err, errBoom) {
		t.Fatalf("StartServer with a failing runner: %v, want boom", err)
	}
	wantState(t, n, 3, nodeapi.StateSleeping)
	wantNoListener(t, addr)

	addr = p.addr()
	if reason := join(t, addr); !strings.HasPrefix(reason, "The server is busy") {
		t.Errorf("a join that fails to wake got %q, want the busy message", reason)
	}
	wantState(t, n, 3, nodeapi.StateSleeping)

	r.setErr(nil)
	if reason := join(t, p.addr()); !strings.HasPrefix(reason, "Waking the server up") {
		t.Errorf("a join got %q, want the waking message", reason)
	}
	wantEvent(t, events, 3, nodeapi.StateSleeping, nodeapi.StateStarting)
	if got := p.askedFor(); !slices.Equal(got, []int{25565, 25565, 25565}) {
		t.Errorf("listened on %v, want the server's port again after each failed wake", got)
	}
}

func TestAWakeThatCannotListenAgainStopsTheServer(t *testing.T) {
	n, r, events, p := newSleepyNode(t)
	putToSleep(t, n, events, p, 3)
	r.setErr(errors.New("boom"))
	p.setErr(errors.New("address already in use"))
	if err := n.StartServer(t.Context(), sleepyServer(3)); err == nil {
		t.Fatal("StartServer with a failing runner: nil, want its error")
	}
	wantEvent(t, events, 3, nodeapi.StateSleeping, nodeapi.StateStopped)
}

func TestAJoinDuringARestoreIsToldToWait(t *testing.T) {
	n, r, events, p := newSleepyNode(t)
	name := backUp(t, n, r, 3, "backed up")
	addr := putToSleep(t, n, events, p, 3)
	release := r.holdWorlds()
	if err := n.RestoreBackup(t.Context(), sleepyServer(3), name); err != nil {
		t.Fatalf("RestoreBackup of a sleeping server: %v", err)
	}
	if reason := join(t, addr); !strings.HasPrefix(reason, "The server is busy") {
		t.Errorf("a join during a restore got %q, want the busy message", reason)
	}
	release()
	waitTask(t, n, 3)
	if reason := join(t, addr); !strings.HasPrefix(reason, "Waking the server up") {
		t.Errorf("a join after the restore got %q, want the waking message", reason)
	}
	wantEvent(t, events, 3, nodeapi.StateSleeping, nodeapi.StateStarting)
}

func TestShutdownLetsASleepingServerGo(t *testing.T) {
	// The panel puts it back to sleep when cblstk starts again.
	n, _, events, p := newSleepyNode(t)
	addr := putToSleep(t, n, events, p, 3)
	if err := n.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if ev, open := <-events; open {
		t.Errorf("shutdown sent %+v, want the server left sleeping", ev)
	}
	wantNoListener(t, addr)
}

func TestUpdateServer(t *testing.T) {
	ping := &pinger{players: &mcproto.Players{Online: 0, Max: 20}}
	n, r, events := newTestNodeWith(t, config{numCPU: 1, ping: ping.ping, listen: (&ports{}).listen})
	ctx := t.Context()
	noPort := testServer(7)
	noPort.Port = 0 // as a server the node took back knows it
	if err := n.StartServer(ctx, noPort); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 7, nodeapi.StateStopped, nodeapi.StateStarting)
	r.last().emit(doneLine)
	wantEvent(t, events, 7, nodeapi.StateStarting, nodeapi.StateRunning)
	n.sample(ctx, t0)

	s := sleepyServer(7)
	s.Port = 25570
	if err := n.UpdateServer(ctx, s); err != nil {
		t.Fatalf("UpdateServer: %v", err)
	}
	n.sample(ctx, t0.Add(10*time.Second))
	n.sample(ctx, t0.Add(70*time.Second))
	ping.mu.Lock()
	addrs := slices.Clone(ping.addrs)
	ping.mu.Unlock()
	if !slices.Equal(addrs, []string{"127.0.0.1:25570", "127.0.0.1:25570"}) {
		t.Errorf("pinged %q, want only the updated port", addrs)
	}
	wantEvent(t, events, 7, nodeapi.StateRunning, nodeapi.StateStopping)

	if err := n.UpdateServer(ctx, testServer(99)); err != nil {
		t.Errorf("UpdateServer of a server the node never ran: %v, want nil", err)
	}
	list, _ := n.ListServers(ctx)
	if len(list) != 1 {
		t.Errorf("listed %+v, want only server 7", list)
	}
}
