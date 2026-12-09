package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
)

// tokenSize is the randomness in a session token, in bytes.
const tokenSize = 32

// NewToken returns a new session token: 32 random bytes in unpadded
// base64url, safe in a cookie.
func NewToken() string {
	b := make([]byte, tokenSize)
	_, _ = rand.Read(b) // never fails: crypto/rand crashes the program instead
	return base64.RawURLEncoding.EncodeToString(b)
}

// HashToken returns the SHA-256 of token, the form the database stores, so
// a copy of the database holds no usable session. The token is random and
// long, so a fast hash is enough; it needs no salt.
func HashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
