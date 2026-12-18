package mcproto

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
)

func unhex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The protocol's documented VarInt examples.
var varInts = []struct {
	v   int32
	hex string
}{
	{0, "00"},
	{1, "01"},
	{2, "02"},
	{127, "7f"},
	{128, "80 01"},
	{255, "ff 01"},
	{25565, "dd c7 01"},
	{2097151, "ff ff 7f"},
	{2147483647, "ff ff ff ff 07"},
	{-1, "ff ff ff ff 0f"},
	{-2147483648, "80 80 80 80 08"},
}

func TestVarInt(t *testing.T) {
	for _, tt := range varInts {
		t.Run(tt.hex, func(t *testing.T) {
			want := unhex(t, tt.hex)
			if got := AppendVarInt(nil, tt.v); !bytes.Equal(got, want) {
				t.Errorf("AppendVarInt(%d) = % x, want % x", tt.v, got, want)
			}
			r := bytes.NewReader(want)
			got, err := ReadVarInt(r)
			if err != nil || got != tt.v || r.Len() != 0 {
				t.Errorf("ReadVarInt(% x) = %d, %v, %d bytes left; want %d", want, got, err, r.Len(), tt.v)
			}
		})
	}
}

func TestReadVarIntRefuses(t *testing.T) {
	tests := []struct {
		name, hex string
		want      error
	}{
		{name: "empty", hex: "", want: io.EOF},
		{name: "cut short", hex: "80 80", want: io.ErrUnexpectedEOF},
		{name: "six bytes", hex: "80 80 80 80 80 01", want: ErrVarIntTooLong},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := bytes.NewReader(unhex(t, tt.hex))
			if got, err := ReadVarInt(r); got != 0 || !errors.Is(err, tt.want) {
				t.Errorf("ReadVarInt = %d, %v; want 0, %v", got, err, tt.want)
			}
			if consumed := len(unhex(t, tt.hex)) - r.Len(); consumed > MaxVarIntLen {
				t.Errorf("read %d bytes, more than a VarInt's %d", consumed, MaxVarIntLen)
			}
		})
	}
}

func TestString(t *testing.T) {
	b := AppendString(nil, "localhost")
	if want := unhex(t, "09 6c 6f 63 61 6c 68 6f 73 74"); !bytes.Equal(b, want) {
		t.Errorf("AppendString = % x, want % x", b, want)
	}
	tests := []struct {
		name    string
		give    []byte
		max     int
		want    string
		wantErr bool
	}{
		{name: "a string", give: b, max: 255, want: "localhost"},
		{name: "as long as max", give: b, max: 9, want: "localhost"},
		{name: "empty", give: []byte{0}, max: 255, want: ""},
		{name: "longer than max", give: b, max: 8, wantErr: true},
		{name: "longer than the data", give: unhex(t, "05 61 62"), max: 255, wantErr: true},
		{name: "a negative length", give: unhex(t, "ff ff ff ff 0f"), max: 255, wantErr: true},
		{name: "not UTF-8", give: unhex(t, "02 c3 28"), max: 255, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ReadString(bytes.NewReader(tt.give), tt.max)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("ReadString = %q, %v; want %q, error %t", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

// What a 1.21.4 client (protocol 769) sends to ping localhost:25565: the
// handshake, asking for status, then the status request.
const clientPing = "10 00 81 06 09 6c 6f 63 61 6c 68 6f 73 74 63 dd 01" + "01 00"

func TestHandshake(t *testing.T) {
	h := Handshake{Protocol: 769, Host: "localhost", Port: 25565, Next: NextStatus}
	got := AppendPacket(nil, h.Packet())
	got = AppendPacket(got, Packet{ID: 0})
	if want := unhex(t, clientPing); !bytes.Equal(got, want) {
		t.Errorf("handshake and request = % x\nwant                  % x", got, want)
	}
}

func TestReadPacket(t *testing.T) {
	tests := []struct {
		name    string
		hex     string
		max     int
		want    Packet
		wantErr string
	}{
		{name: "the handshake", hex: clientPing, max: 512, want: Packet{ID: 0, Data: unhex(t, "81 06 09 6c 6f 63 61 6c 68 6f 73 74 63 dd 01")}},
		{name: "a status request", hex: "01 00", max: 512, want: Packet{ID: 0, Data: []byte{}}},
		{name: "a ping", hex: "09 01 00 00 00 00 00 00 00 2a", max: 512, want: Packet{ID: 1, Data: unhex(t, "00 00 00 00 00 00 00 2a")}},
		{name: "exactly max", hex: "03 00 61 62", max: 3, want: Packet{ID: 0, Data: []byte("ab")}},
		{name: "longer than max", hex: "04 00 61 62 63", max: 3, wantErr: "longer than"},
		{name: "a huge length", hex: "ff ff ff ff 07", max: 512, wantErr: "longer than"},
		{name: "a negative length", hex: "ff ff ff ff 0f", max: 512, wantErr: "length"},
		{name: "no ID", hex: "00", max: 512, wantErr: "length"},
		{name: "cut short", hex: "05 00 61", max: 512, wantErr: "unexpected EOF"},
		{name: "a length and no body", hex: "05", max: 512, wantErr: "unexpected EOF"},
		{name: "an ID cut short", hex: "01 80", max: 512, wantErr: "unexpected EOF"},
		{name: "nothing", hex: "", max: 512, wantErr: "EOF"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ReadPacket(bytes.NewReader(unhex(t, tt.hex)), tt.max)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ReadPacket = %+v, %v; want an error with %q", got, err, tt.wantErr)
				}
				return
			}
			if err != nil || got.ID != tt.want.ID || !bytes.Equal(got.Data, tt.want.Data) {
				t.Errorf("ReadPacket = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

// counter counts the bytes read through it.
type counter struct {
	r io.Reader
	n int
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func FuzzReadPacket(f *testing.F) {
	for _, s := range []string{clientPing, "01 00", "09 01 00 00 00 00 00 00 00 2a", "ff ff ff ff 07", "80 80 80 80 80 01", ""} {
		f.Add(unhex(f, s))
	}
	const max = 512
	f.Fuzz(func(t *testing.T, data []byte) {
		c := &counter{r: bytes.NewReader(data)}
		p, err := ReadPacket(c, max)
		if c.n > MaxVarIntLen+max {
			t.Fatalf("read %d bytes for a packet of at most %d", c.n, max)
		}
		if err != nil {
			return
		}
		again, err := ReadPacket(bytes.NewReader(AppendPacket(nil, p)), max)
		if err != nil || again.ID != p.ID || !bytes.Equal(again.Data, p.Data) {
			t.Fatalf("packet %+v did not round-trip: %+v, %v", p, again, err)
		}
	})
}
