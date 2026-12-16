package mcproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// What a 1.21.4 client sends to join localhost:25565 as "steve": the
// handshake, asking to log in, then Login Start with the name and a UUID.
const clientLogin = "10 00 81 06 09 6c 6f 63 61 6c 68 6f 73 74 63 dd 02" +
	"17 00 05 73 74 65 76 65" + " 45 66 e6 9f c9 07 48 ee 8d 71 d7 ba 5a a0 0d 20"

// A ping after the status: packet 1 with an 8-byte payload, 42.
const clientPingPayload = "09 01 00 00 00 00 00 00 00 2a"

// waker counts the wakes a Sleeper asks for, and fails them with err.
type waker struct {
	n   atomic.Int32
	err error
}

func (w *waker) wake() error {
	w.n.Add(1)
	return w.err
}

func newSleeper(w *waker) *Sleeper {
	return &Sleeper{Wake: w.wake, Log: slog.New(slog.DiscardHandler)}
}

// readAll reads the packets in b, which must hold nothing else.
func readAll(t *testing.T, b []byte) []Packet {
	t.Helper()
	r := bytes.NewReader(b)
	var ps []Packet
	for r.Len() > 0 {
		p, err := ReadPacket(r, maxStatus)
		if err != nil {
			t.Fatalf("answer % x: %v", b, err)
		}
		ps = append(ps, p)
	}
	return ps
}

// jsonString reads the packet's data as one string holding JSON.
func jsonString(t *testing.T, p Packet, v any) {
	t.Helper()
	r := bytes.NewReader(p.Data)
	s, err := ReadString(r, maxStatus)
	if err != nil || r.Len() != 0 {
		t.Fatalf("packet %d: %q, %v, %d bytes after it", p.ID, s, err, r.Len())
	}
	if err := json.Unmarshal([]byte(s), v); err != nil {
		t.Fatalf("packet %d: %q: %v", p.ID, s, err)
	}
}

func TestSleeperStatus(t *testing.T) {
	w := &waker{}
	var out bytes.Buffer
	in := unhex(t, clientPing+clientPingPayload)
	if err := newSleeper(w).session(bytes.NewReader(in), &out); err != nil {
		t.Fatalf("session: %v", err)
	}
	ps := readAll(t, out.Bytes())
	if len(ps) != 2 || ps[0].ID != 0 || ps[1].ID != 1 {
		t.Fatalf("answer: %+v, want a status then a pong", ps)
	}
	const want = `{"version":{"name":"Sleeping","protocol":769},"players":{"max":0,"online":0},` +
		`"description":{"text":"Sleeping - join to wake it up"}}`
	var status json.RawMessage
	jsonString(t, ps[0], &status)
	if string(status) != want {
		t.Errorf("status %s\nwant   %s", status, want)
	}
	if !bytes.Equal(ps[1].Data, unhex(t, "00 00 00 00 00 00 00 2a")) {
		t.Errorf("pong % x, want the ping's payload", ps[1].Data)
	}
	if w.n.Load() != 0 {
		t.Errorf("a status ping woke the server")
	}
}

func TestSleeperLogin(t *testing.T) {
	tests := []struct {
		name      string
		wakeErr   error
		logins    int
		wantWakes int32
		want      string
	}{
		{name: "one login wakes it", logins: 1, wantWakes: 1, want: "Waking the server up: join again in a minute"},
		{name: "a second login wakes it once", logins: 2, wantWakes: 1, want: "Waking the server up: join again in a minute"},
		{name: "busy", wakeErr: errors.New("busy"), logins: 1, wantWakes: 1, want: "The server is busy: try again in a minute"},
		{name: "busy asks again on the next login", wakeErr: errors.New("busy"), logins: 2, wantWakes: 2, want: "The server is busy: try again in a minute"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := &waker{err: tt.wakeErr}
			s := newSleeper(w)
			for range tt.logins {
				var out bytes.Buffer
				if err := s.session(bytes.NewReader(unhex(t, clientLogin)), &out); err != nil {
					t.Fatalf("session: %v", err)
				}
				ps := readAll(t, out.Bytes())
				if len(ps) != 1 || ps[0].ID != 0 {
					t.Fatalf("answer: %+v, want one disconnect", ps)
				}
				var reason string
				jsonString(t, ps[0], &reason)
				if reason != tt.want {
					t.Errorf("disconnect %q, want %q", reason, tt.want)
				}
			}
			if got := w.n.Load(); got != tt.wantWakes {
				t.Errorf("%d wakes, want %d", got, tt.wantWakes)
			}
		})
	}
}

func TestSleeperRefuses(t *testing.T) {
	tests := []struct {
		name, hex string
		wantErr   string
	}{
		{name: "a legacy ping", hex: "fe 01 fa 00 0b 00 4d 00 43", wantErr: "legacy"},
		{name: "nothing", hex: "", wantErr: "EOF"},
		{name: "a packet too long", hex: "82 04 00", wantErr: "longer than"},
		{name: "not a handshake", hex: "01 05", wantErr: "packet 5"},
		{name: "an unknown next state", hex: "10 00 81 06 09 6c 6f 63 61 6c 68 6f 73 74 63 dd 07", wantErr: "next state 7"},
		{name: "a handshake without a protocol", hex: "01 00", wantErr: "handshake: protocol"},
		{name: "a handshake without a host", hex: "03 00 81 06", wantErr: "handshake: host"},
		{name: "a handshake without a port", hex: "0e 00 81 06 09 6c 6f 63 61 6c 68 6f 73 74 63", wantErr: "handshake: port"},
		{name: "a handshake without a next state", hex: "0f 00 81 06 09 6c 6f 63 61 6c 68 6f 73 74 63 dd", wantErr: "handshake: next state"},
		{name: "data after the handshake", hex: "11 00 81 06 09 6c 6f 63 61 6c 68 6f 73 74 63 dd 01 00", wantErr: "handshake"},
		{name: "a login without Login Start", hex: "10 00 81 06 09 6c 6f 63 61 6c 68 6f 73 74 63 dd 02", wantErr: "EOF"},
		{name: "a login with another packet", hex: "10 00 81 06 09 6c 6f 63 61 6c 68 6f 73 74 63 dd 02" + "02 01 00", wantErr: "packet 1"},
		{name: "a login without a name", hex: "10 00 81 06 09 6c 6f 63 61 6c 68 6f 73 74 63 dd 02" + "02 00 40", wantErr: "name"},
		{name: "a status without a request", hex: "10 00 81 06 09 6c 6f 63 61 6c 68 6f 73 74 63 dd 01", wantErr: "status request"},
		{name: "a status request with data", hex: "10 00 81 06 09 6c 6f 63 61 6c 68 6f 73 74 63 dd 01" + "02 00 00", wantErr: "status request"},
		{name: "a ping of 4 bytes", hex: clientPing + "05 01 00 00 00 2a", wantErr: "ping"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := &waker{}
			var out bytes.Buffer
			err := newSleeper(w).session(bytes.NewReader(unhex(t, tt.hex)), &out)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("session = %v, want an error with %q", err, tt.wantErr)
			}
			if w.n.Load() != 0 {
				t.Error("woke the server")
			}
			if tt.name != "a ping of 4 bytes" && out.Len() != 0 {
				t.Errorf("answered % x", out.Bytes())
			}
		})
	}
}

// failingWriter fails every write after its first ok ones.
type failingWriter struct{ ok int }

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.ok == 0 {
		return 0, errors.New("connection reset")
	}
	w.ok--
	return len(p), nil
}

func TestSleeperClientGone(t *testing.T) {
	tests := []struct {
		name, hex string
		ok        int
		wantErr   string
	}{
		{name: "before the status", hex: clientPing, wantErr: "sleeper: status: connection reset"},
		{name: "before the pong", hex: clientPing + clientPingPayload, ok: 1, wantErr: "sleeper: pong: connection reset"},
		{name: "before the disconnect", hex: clientLogin, wantErr: "sleeper: disconnect: connection reset"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := newSleeper(&waker{}).session(bytes.NewReader(unhex(t, tt.hex)), &failingWriter{ok: tt.ok})
			if err == nil || err.Error() != tt.wantErr {
				t.Errorf("session = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// brokenListener fails every Accept.
type brokenListener struct{ net.Listener }

func (brokenListener) Accept() (net.Conn, error) { return nil, errors.New("too many open files") }

func TestSleeperServeFails(t *testing.T) {
	err := newSleeper(&waker{}).Serve(brokenListener{})
	if err == nil || err.Error() != "sleeper: too many open files" {
		t.Errorf("Serve = %v, want the Accept error", err)
	}
}

// serve starts s on a loopback port and returns its address, and stop,
// which closes the listener and returns what Serve returned, within 5 s.
// The test's cleanup calls stop too.
func serve(t *testing.T, s *Sleeper) (string, func() error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ln) }()
	stop := sync.OnceValue(func() error {
		_ = ln.Close()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			return errors.New("Serve did not return after the listener closed")
		}
	})
	t.Cleanup(func() { _ = stop() })
	return ln.Addr().String(), stop
}

func dial(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// closedWithin reports whether the server closes c, unanswered, within d.
func closedWithin(t *testing.T, c net.Conn, d time.Duration) bool {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(d))
	n, err := c.Read(make([]byte, 1))
	return n == 0 && errors.Is(err, io.EOF)
}

func TestSleeperServe(t *testing.T) {
	w := &waker{}
	addr, stop := serve(t, newSleeper(w))

	players, err := Ping(t.Context(), addr)
	if err != nil || players != (Players{}) {
		t.Errorf("Ping = %+v, %v; want 0 of 0", players, err)
	}

	c := dial(t, addr)
	if _, err := c.Write(unhex(t, clientLogin)); err != nil {
		t.Fatal(err)
	}
	p, err := ReadPacket(c, maxStatus)
	if err != nil || p.ID != 0 {
		t.Fatalf("login answer: %+v, %v", p, err)
	}
	if w.n.Load() != 1 {
		t.Errorf("%d wakes, want 1", w.n.Load())
	}

	if err := stop(); err != nil {
		t.Errorf("Serve after Close = %v, want nil", err)
	}
}

func TestSleeperDropsASlowClient(t *testing.T) {
	s := &Sleeper{Wake: (&waker{}).wake, timeout: 100 * time.Millisecond} // logs to slog's default
	addr, _ := serve(t, s)
	c := dial(t, addr)
	if _, err := c.Write(unhex(t, "10 00")); err != nil { // half a handshake
		t.Fatal(err)
	}
	if !closedWithin(t, c, 2*time.Second) {
		t.Error("a client that stopped sending was not dropped")
	}
}

func TestSleeperLimitsConnections(t *testing.T) {
	addr, _ := serve(t, newSleeper(&waker{}))
	idle := make([]net.Conn, maxSleeperConns)
	for i := range idle {
		idle[i] = dial(t, addr)
		if _, err := idle[i].Write([]byte{0x10}); err != nil { // so it has been accepted
			t.Fatal(err)
		}
	}
	// The listener accepts in order, so the idle ones hold every slot once
	// this one is turned away.
	extra := dial(t, addr)
	if !closedWithin(t, extra, 2*time.Second) {
		t.Fatalf("connection %d was not turned away", maxSleeperConns+1)
	}
	_ = idle[0].Close()
	// A slot frees up once the first one's session ends.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c := dial(t, addr)
		if _, err := c.Write(unhex(t, clientPing)); err != nil {
			t.Fatal(err)
		}
		_ = c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		if p, err := ReadPacket(c, maxStatus); err == nil && p.ID == 0 {
			return
		}
		_ = c.Close()
	}
	t.Error("no connection was served after one of the idle ones closed")
}

func FuzzSleeper(f *testing.F) {
	for _, s := range []string{clientPing + clientPingPayload, clientLogin, "fe 01", "82 04 00", ""} {
		f.Add(unhex(f, s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		w := &waker{}
		c := &counter{r: bytes.NewReader(data)}
		var out bytes.Buffer
		_ = newSleeper(w).session(c, &out)
		// A handshake, a request and a ping, or a handshake and a Login
		// Start: three packets at most.
		if c.n > 3*(MaxVarIntLen+maxSleeperPacket) {
			t.Fatalf("read %d bytes", c.n)
		}
		if w.n.Load() > 1 {
			t.Fatalf("%d wakes from one session", w.n.Load())
		}
		if out.Len() > 1024 {
			t.Fatalf("answered %d bytes", out.Len())
		}
	})
}
