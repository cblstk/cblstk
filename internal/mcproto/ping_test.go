package mcproto

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A vanilla 1.21.4 server's status, with a player sample, which Ping ignores.
const vanillaStatus = `{"version":{"name":"1.21.4","protocol":769},"enforcesSecureChat":true,` +
	`"description":"A Minecraft Server","players":{"max":20,"online":2,` +
	`"sample":[{"name":"thinkofdeath","id":"4566e69f-c907-48ee-8d71-d7ba5aa00d20"}]}}`

// statusPacket is a status response holding json.
func statusPacket(json string) []byte {
	return AppendPacket(nil, Packet{ID: 0, Data: AppendString(nil, json)})
}

// fakeServer accepts one connection on loopback, reads the client's
// handshake and request, and answers with reply. It returns its address and
// what the client sent.
func fakeServer(t *testing.T, reply []byte) (string, <-chan []byte) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	got := make(chan []byte, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		var sent bytes.Buffer
		for range 2 { // handshake and status request
			p, err := ReadPacket(conn, 512)
			if err != nil {
				break
			}
			sent.Write(AppendPacket(nil, p))
		}
		got <- sent.Bytes()
		switch {
		case reply == nil:
			time.Sleep(time.Minute) // a server that never answers
		case len(reply) > 0:
			_, _ = conn.Write(reply)
			_, _ = io.Copy(io.Discard, conn) // until the client closes
		}
	}()
	return ln.Addr().String(), got
}

func TestPing(t *testing.T) {
	addr, sent := fakeServer(t, statusPacket(vanillaStatus))
	players, err := Ping(t.Context(), addr)
	if err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if players != (Players{Online: 2, Max: 20}) {
		t.Errorf("Ping = %+v, want 2 of 20", players)
	}
	_, port, _ := net.SplitHostPort(addr)
	h := Handshake{Protocol: -1, Host: "127.0.0.1", Port: mustPort(t, port), Next: NextStatus}
	want := AppendPacket(AppendPacket(nil, h.Packet()), Packet{ID: 0})
	if got := <-sent; !bytes.Equal(got, want) {
		t.Errorf("client sent % x, want % x", got, want)
	}
}

func mustPort(t *testing.T, s string) uint16 {
	t.Helper()
	p, err := strconv.ParseUint(s, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	return uint16(p)
}

func TestPingRefuses(t *testing.T) {
	tests := []struct {
		name  string
		reply []byte
		want  string
	}{
		{name: "no players", reply: statusPacket(`{"version":{"name":"x","protocol":1},"description":"hi"}`), want: "no player count"},
		{name: "no online count", reply: statusPacket(`{"players":{"max":20}}`), want: "no player count"},
		{name: "a negative count", reply: statusPacket(`{"players":{"max":20,"online":-1}}`), want: "player count"},
		{name: "not JSON", reply: statusPacket(`<html>`), want: "status"},
		{name: "another packet", reply: AppendPacket(nil, Packet{ID: 1, Data: []byte{0}}), want: "packet 1"},
		{name: "a disconnect", reply: []byte{}, want: "EOF"},
		{name: "a response too long", reply: AppendVarInt(nil, maxStatus+1), want: "longer than"},
		{name: "a status that is not UTF-8", reply: AppendPacket(nil, Packet{ID: 0, Data: AppendString(nil, "\xff")}), want: "not UTF-8"},
		{name: "trailing data in the packet", reply: AppendPacket(nil, Packet{ID: 0, Data: append(AppendString(nil, `{"players":{"max":1,"online":0}}`), 0)}), want: "after the status"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			addr, _ := fakeServer(t, tt.reply)
			if p, err := Ping(t.Context(), addr); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Ping = %+v, %v; want an error with %q", p, err, tt.want)
			}
		})
	}
}

func TestPingEndsWithItsContext(t *testing.T) {
	addr, _ := fakeServer(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Ping(ctx, addr); err == nil {
		t.Fatal("Ping of a server that never answers: no error")
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("Ping took %s after its context ended", took)
	}
}

func TestPingNobodyListening(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	if _, err := Ping(t.Context(), addr); err == nil {
		t.Error("Ping with nobody listening: no error")
	}
	if _, err := Ping(t.Context(), "127.0.0.1"); err == nil {
		t.Error("Ping of an address without a port: no error")
	}
	var opErr *net.OpError
	_, err = Ping(t.Context(), addr)
	if !errors.As(err, &opErr) {
		t.Errorf("Ping = %v, want the dial's error wrapped", err)
	}
}

func FuzzReadStatus(f *testing.F) {
	f.Add(statusPacket(vanillaStatus))
	f.Add(statusPacket(`{"players":{"max":1,"online":0}}`))
	f.Add(AppendVarInt(nil, maxStatus+1))
	f.Fuzz(func(t *testing.T, data []byte) {
		c := &counter{r: bytes.NewReader(data)}
		p, err := readStatus(c)
		if c.n > MaxVarIntLen+maxStatus {
			t.Fatalf("read %d bytes for a status of at most %d", c.n, maxStatus)
		}
		if err == nil && (p.Online < 0 || p.Max < 0) {
			t.Fatalf("readStatus = %+v: a negative count", p)
		}
	})
}
