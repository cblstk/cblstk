package mcproto

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// MaxVarIntLen is the most bytes a VarInt takes.
const MaxVarIntLen = 5

// ErrVarIntTooLong means a VarInt went on past its fifth byte.
var ErrVarIntTooLong = errors.New("mcproto: VarInt longer than 5 bytes")

// AppendVarInt appends v as a VarInt: 7 bits a byte, least significant
// first, the high bit set on every byte but the last. A negative v takes 5
// bytes, as its two's complement.
func AppendVarInt(b []byte, v int32) []byte {
	u := uint32(v)
	for u >= 0x80 {
		b = append(b, byte(u)|0x80)
		u >>= 7
	}
	return append(b, byte(u))
}

// ReadVarInt reads one VarInt, a byte at a time, and never more than
// MaxVarIntLen bytes. It returns io.EOF only when r had no byte at all.
func ReadVarInt(r io.ByteReader) (int32, error) {
	var u uint32
	for i := range MaxVarIntLen {
		c, err := r.ReadByte()
		if err != nil {
			if i > 0 && errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return 0, err
		}
		u |= uint32(c&0x7f) << (7 * i)
		if c < 0x80 {
			return int32(u), nil
		}
	}
	return 0, ErrVarIntTooLong
}

// AppendString appends s with its length in bytes as a VarInt.
func AppendString(b []byte, s string) []byte {
	b = AppendVarInt(b, int32(len(s)))
	return append(b, s...)
}

// ReadString reads a string of at most max bytes, which must be UTF-8.
func ReadString(r *bytes.Reader, max int) (string, error) {
	n, err := ReadVarInt(r)
	if err != nil {
		return "", fmt.Errorf("mcproto: string length: %w", err)
	}
	if n < 0 || int(n) > max || int(n) > r.Len() {
		return "", fmt.Errorf("mcproto: a string of %d bytes, with at most %d allowed and %d left", n, max, r.Len())
	}
	b := make([]byte, n)
	_, _ = r.Read(b) // r holds at least n bytes
	if !utf8.Valid(b) {
		return "", errors.New("mcproto: a string that is not UTF-8")
	}
	return string(b), nil
}

// Packet is one packet, without its framing: its ID, and the data after it.
type Packet struct {
	ID   int32
	Data []byte
}

// AppendPacket appends p, framed: the length of the ID and the data, as a
// VarInt, then both.
func AppendPacket(b []byte, p Packet) []byte {
	body := AppendVarInt(nil, p.ID)
	b = AppendVarInt(b, int32(len(body)+len(p.Data)))
	b = append(b, body...)
	return append(b, p.Data...)
}

// ReadPacket reads one packet whose length, ID included, is at most max.
// It reads nothing past the packet, and refuses a longer one before
// reading its body.
func ReadPacket(r io.Reader, max int) (Packet, error) {
	n, err := ReadVarInt(byteReader{r})
	if err != nil {
		return Packet{}, fmt.Errorf("mcproto: packet length: %w", err)
	}
	if n < 1 {
		return Packet{}, fmt.Errorf("mcproto: packet length %d", n)
	}
	if int(n) > max {
		return Packet{}, fmt.Errorf("mcproto: a packet of %d bytes, longer than %d", n, max)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return Packet{}, fmt.Errorf("mcproto: packet: %w", eofIsUnexpected(err))
	}
	br := bytes.NewReader(body)
	id, err := ReadVarInt(br)
	if err != nil {
		return Packet{}, fmt.Errorf("mcproto: packet ID: %w", eofIsUnexpected(err))
	}
	return Packet{ID: id, Data: body[len(body)-br.Len():]}, nil
}

func eofIsUnexpected(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// byteReader reads one byte at a time from r, so ReadPacket never reads
// ahead of a packet.
type byteReader struct{ r io.Reader }

func (b byteReader) ReadByte() (byte, error) {
	var c [1]byte
	if _, err := io.ReadFull(b.r, c[:]); err != nil {
		return 0, err
	}
	return c[0], nil
}

// NextStatus is the handshake's next state for a status request.
const NextStatus = 1

// Handshake is the first packet a client sends.
type Handshake struct {
	Protocol int32 // the client's protocol version
	Host     string
	Port     uint16
	Next     int32 // NextStatus, or 2 for a login
}

// Packet returns h as packet 0.
func (h Handshake) Packet() Packet {
	b := AppendVarInt(nil, h.Protocol)
	b = AppendString(b, h.Host)
	b = binary.BigEndian.AppendUint16(b, h.Port)
	return Packet{ID: 0, Data: AppendVarInt(b, h.Next)}
}
