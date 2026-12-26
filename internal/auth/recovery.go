package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"strings"
)

const (
	recoveryCodes     = 10 // how many a user gets at once
	recoveryCodeSize  = 10 // bytes: too many values to guess, and no padding in base32
	recoveryCodeGroup = 4  // characters between two dashes
)

// RecoveryCode stands in for a code from the authenticator app, once, for a
// user who lost it. Get one from NewRecoveryCodes or ParseRecoveryCode.
type RecoveryCode struct {
	key [recoveryCodeSize]byte
}

// NewRecoveryCodes returns a user's set of random codes.
func NewRecoveryCodes() []RecoveryCode {
	codes := make([]RecoveryCode, recoveryCodes)
	for i := range codes {
		_, _ = rand.Read(codes[i].key[:]) // never fails: crypto/rand crashes the program instead
	}
	return codes
}

// ParseRecoveryCode reads a code as a person types it: in any case, with or
// without dashes and spaces. It reports whether s has the form of one, which
// no code from an authenticator app has.
func ParseRecoveryCode(s string) (RecoveryCode, bool) {
	s = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s))
	key, err := secretEncoding.DecodeString(s)
	// The decoder overlooks line breaks and one character too many, so the
	// key must also give s again.
	if err != nil || len(key) != recoveryCodeSize || secretEncoding.EncodeToString(key) != s {
		return RecoveryCode{}, false
	}
	return RecoveryCode{key: [recoveryCodeSize]byte(key)}, true
}

// String is the code as the user sees it: base32 in groups of four.
func (c RecoveryCode) String() string {
	s := secretEncoding.EncodeToString(c.key[:])
	var groups []string
	for ; s != ""; s = s[recoveryCodeGroup:] {
		groups = append(groups, s[:recoveryCodeGroup])
	}
	return strings.Join(groups, "-")
}

// Hash returns the SHA-256 of c, the form the database stores. Like a
// session token, a code is random and long enough for a fast hash.
func (c RecoveryCode) Hash() []byte {
	sum := sha256.Sum256(c.key[:])
	return sum[:]
}
