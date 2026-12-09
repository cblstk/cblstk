package auth

import (
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func TestNewToken(t *testing.T) {
	a, b := NewToken(), NewToken()
	if a == b {
		t.Fatalf("two new tokens are equal: %s", a)
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(a)
	if err != nil || len(raw) != 32 {
		t.Errorf("NewToken() = %q: %d bytes of unpadded base64url, %v; want 32 bytes", a, len(raw), err)
	}
}

func TestHashToken(t *testing.T) {
	// The SHA-256 of "abc" (FIPS 180-2 appendix B.1).
	if got := hex.EncodeToString(HashToken("abc")); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Errorf("HashToken(abc) = %s, want the SHA-256 of abc", got)
	}
	if string(HashToken("abd")) == string(HashToken("abc")) {
		t.Errorf("HashToken gives two tokens the same hash")
	}
}
