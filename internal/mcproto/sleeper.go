package mcproto

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"
)

const (
	// maxSleeperPacket bounds every packet a Sleeper reads.
	maxSleeperPacket = 512
	// maxSleeperConns is how many clients a Sleeper serves at once; one more
	// is closed as soon as it is accepted.
	maxSleeperConns = 32
	// sleeperTimeout bounds a client's whole session.
	sleeperTimeout = 5 * time.Second
	// maxNameBytes bounds a player's name in Login Start: 16 characters.
	maxNameBytes = 16 * utf8MaxBytes
	utf8MaxBytes = 4
	// legacyPing is the first byte of the pre-1.7 ping, which no Sleeper
	// answers.
	legacyPing = 0xfe

	nextLogin    = 2
	nextTransfer = 3

	wakingReason = "Waking the server up: join again in a minute"
	busyReason   = "The server is busy: try again in a minute"
)

// sleepingStatus is the status a Sleeper answers with, for the client's
// protocol version, so the server list shows no version warning.
const sleepingStatus = `{"version":{"name":"Sleeping","protocol":%d},"players":{"max":0,"online":0},` +
	`"description":{"text":"Sleeping - join to wake it up"}}`

// Sleeper answers on the port of a server that sleeps. A status ping gets
// a "sleeping" message, and a login gets a disconnect that tells the player
// to join again, after asking Wake to start the server.
type Sleeper struct {
	// Wake starts waking the server up, and returns at once: it is called
	// on a client's session, with the Sleeper's lock held. An error (the
	// server is busy) tells the player to try again, and the next login
	// calls Wake again. Once Wake succeeds, it is not called again.
	Wake func() error
	Log  *slog.Logger

	timeout time.Duration // 0 is sleeperTimeout; tests set it

	mu    sync.Mutex
	woken bool
}

// Serve answers the clients that ln accepts, until ln is closed, then
// waits for the sessions still running (5 s at most) and returns nil.
func (s *Sleeper) Serve(ln net.Listener) error {
	slots := make(chan struct{}, maxSleeperConns)
	var sessions sync.WaitGroup
	defer sessions.Wait()
	for {
		conn, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("sleeper: %w", err)
		}
		select {
		case slots <- struct{}{}:
			sessions.Go(func() {
				defer func() { <-slots }()
				s.serveConn(conn)
			})
		default:
			_ = conn.Close()
		}
	}
}

func (s *Sleeper) serveConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	timeout := s.timeout
	if timeout == 0 {
		timeout = sleeperTimeout
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if err := s.session(conn, conn); err != nil {
		s.log().Debug("sleeper: a client left", "addr", conn.RemoteAddr(), "err", err)
	}
}

// session reads one client's packets from r and writes its answers to w.
func (s *Sleeper) session(r io.Reader, w io.Writer) error {
	var first [1]byte
	if _, err := io.ReadFull(r, first[:]); err != nil {
		return fmt.Errorf("sleeper: %w", err)
	}
	if first[0] == legacyPing {
		return errors.New("sleeper: a legacy ping, left unanswered")
	}
	r = io.MultiReader(bytes.NewReader(first[:]), r)
	p, err := ReadPacket(r, maxSleeperPacket)
	if err != nil {
		return fmt.Errorf("sleeper: %w", err)
	}
	if p.ID != 0 {
		return fmt.Errorf("sleeper: packet %d, not a handshake", p.ID)
	}
	h, err := parseHandshake(p.Data)
	if err != nil {
		return fmt.Errorf("sleeper: %w", err)
	}
	switch h.Next {
	case NextStatus:
		return s.status(r, w, h.Protocol)
	case nextLogin, nextTransfer:
		return s.login(r, w)
	}
	return fmt.Errorf("sleeper: next state %d", h.Next)
}

// status answers a status request with the sleeping status, then a ping
// with its pong.
func (s *Sleeper) status(r io.Reader, w io.Writer, protocol int32) error {
	p, err := ReadPacket(r, maxSleeperPacket)
	if err != nil {
		return fmt.Errorf("sleeper: status request: %w", err)
	}
	if p.ID != 0 || len(p.Data) != 0 {
		return fmt.Errorf("sleeper: status request: packet %d of %d bytes", p.ID, len(p.Data))
	}
	status := Packet{ID: 0, Data: AppendString(nil, fmt.Sprintf(sleepingStatus, protocol))}
	if _, err := w.Write(AppendPacket(nil, status)); err != nil {
		return fmt.Errorf("sleeper: status: %w", err)
	}
	p, err = ReadPacket(r, maxSleeperPacket)
	if err != nil {
		return fmt.Errorf("sleeper: ping: %w", err)
	}
	if p.ID != 1 || len(p.Data) != 8 {
		return fmt.Errorf("sleeper: ping: packet %d of %d bytes", p.ID, len(p.Data))
	}
	if _, err := w.Write(AppendPacket(nil, p)); err != nil {
		return fmt.Errorf("sleeper: pong: %w", err)
	}
	return nil
}

// login reads Login Start, wakes the server, and disconnects the player
// with the reason to join again.
func (s *Sleeper) login(r io.Reader, w io.Writer) error {
	p, err := ReadPacket(r, maxSleeperPacket)
	if err != nil {
		return fmt.Errorf("sleeper: login start: %w", err)
	}
	if p.ID != 0 {
		return fmt.Errorf("sleeper: packet %d, not Login Start", p.ID)
	}
	name, err := ReadString(bytes.NewReader(p.Data), maxNameBytes)
	if err != nil {
		return fmt.Errorf("sleeper: login start: name: %w", err)
	}
	reason, _ := json.Marshal(s.wake(name)) // a string always marshals
	disconnect := Packet{ID: 0, Data: AppendString(nil, string(reason))}
	if _, err := w.Write(AppendPacket(nil, disconnect)); err != nil {
		return fmt.Errorf("sleeper: disconnect: %w", err)
	}
	return nil
}

// wake calls Wake unless it already succeeded, and returns the reason to
// give the player.
func (s *Sleeper) wake(player string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.woken {
		return wakingReason
	}
	if err := s.Wake(); err != nil {
		s.log().Info("sleeper: a login could not wake the server", "player", player, "err", err)
		return busyReason
	}
	s.woken = true
	s.log().Info("sleeper: a login wakes the server", "player", player)
	return wakingReason
}

func (s *Sleeper) log() *slog.Logger {
	if s.Log == nil {
		return slog.Default()
	}
	return s.Log
}

// parseHandshake reads a handshake's data, which must hold nothing else.
func parseHandshake(data []byte) (Handshake, error) {
	r := bytes.NewReader(data)
	var h Handshake
	var err error
	if h.Protocol, err = ReadVarInt(r); err != nil {
		return h, fmt.Errorf("handshake: protocol: %w", err)
	}
	if h.Host, err = ReadString(r, 255); err != nil {
		return h, fmt.Errorf("handshake: host: %w", err)
	}
	var port [2]byte
	if _, err = io.ReadFull(r, port[:]); err != nil {
		return h, fmt.Errorf("handshake: port: %w", err)
	}
	h.Port = binary.BigEndian.Uint16(port[:])
	if h.Next, err = ReadVarInt(r); err != nil {
		return h, fmt.Errorf("handshake: next state: %w", err)
	}
	if r.Len() != 0 {
		return h, fmt.Errorf("handshake: %d bytes after it", r.Len())
	}
	return h, nil
}
