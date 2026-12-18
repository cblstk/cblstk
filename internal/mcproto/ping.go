package mcproto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

const (
	// pingTimeout bounds a whole ping, from the dial to the status.
	pingTimeout = 2 * time.Second
	// maxStatus bounds the status response a ping reads.
	maxStatus = 1 << 20
	// pingProtocol is the protocol version a ping announces: by convention,
	// -1 asks only which version the server speaks.
	pingProtocol = -1
)

// Players is a server's player count, from its status.
type Players struct {
	Online, Max int
}

// Ping asks the server at addr, host:port, for its status, and returns its
// player count. It gives up after 2 s, or when ctx ends.
func Ping(ctx context.Context, addr string) (Players, error) {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return Players{}, fmt.Errorf("ping %s: %w", addr, err)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return Players{}, fmt.Errorf("ping %s: port: %w", addr, err)
	}
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return Players{}, fmt.Errorf("ping %s: %w", addr, err)
	}
	defer func() { _ = conn.Close() }()
	// Unblocks a read or a write once ctx ends.
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	h := Handshake{Protocol: pingProtocol, Host: host, Port: uint16(port), Next: NextStatus}
	req := AppendPacket(AppendPacket(nil, h.Packet()), Packet{ID: 0})
	if _, err := conn.Write(req); err != nil {
		return Players{}, fmt.Errorf("ping %s: %w", addr, err)
	}
	players, err := readStatus(conn)
	if err != nil {
		return Players{}, fmt.Errorf("ping %s: %w", addr, err)
	}
	return players, nil
}

// readStatus reads a status response and returns its player count. A
// status without one is an error: the count is never guessed.
func readStatus(r io.Reader) (Players, error) {
	text, err := readStatusText(r)
	if err != nil {
		return Players{}, err
	}
	return parsePlayers(text)
}

// readStatusText reads a status response packet and returns its JSON text.
func readStatusText(r io.Reader) (string, error) {
	p, err := ReadPacket(r, maxStatus)
	if err != nil {
		return "", err
	}
	if p.ID != 0 {
		return "", fmt.Errorf("packet %d, not a status", p.ID)
	}
	br := bytes.NewReader(p.Data)
	text, err := ReadString(br, maxStatus)
	if err != nil {
		return "", err
	}
	if br.Len() != 0 {
		return "", errors.New("data after the status")
	}
	return text, nil
}

// parsePlayers decodes the player count from a status's JSON text, and
// nothing else of it.
func parsePlayers(text string) (Players, error) {
	var status struct {
		Players *struct {
			Online *int `json:"online"`
			Max    *int `json:"max"`
		} `json:"players"`
	}
	if err := json.Unmarshal([]byte(text), &status); err != nil {
		return Players{}, fmt.Errorf("status: %w", err)
	}
	if status.Players == nil || status.Players.Online == nil || status.Players.Max == nil {
		return Players{}, errors.New("status: no player count")
	}
	online, max := *status.Players.Online, *status.Players.Max
	if online < 0 || max < 0 {
		return Players{}, fmt.Errorf("status: player count %d of %d", online, max)
	}
	return Players{Online: online, Max: max}, nil
}
