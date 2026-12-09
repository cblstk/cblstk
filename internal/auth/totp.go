package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // RFC 6238 TOTP: HMAC-SHA-1, which every authenticator app supports
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"time"
)

// TOTP as RFC 6238 and every authenticator app default to: HMAC-SHA-1,
// 6 digits, 30-second steps. A code from the step before or after now is
// accepted, to allow for clock drift and slow typing.
const (
	totpSecretSize = 20 // bytes; RFC 4226 recommends 160 bits
	totpDigits     = 6
	totpPeriod     = 30 // seconds
	totpSkew       = 1  // steps either side of now
	totpIssuer     = "Cobblestack"
)

// ErrInvalidTOTPSecret means a stored or submitted TOTP secret is malformed.
var ErrInvalidTOTPSecret = errors.New("invalid TOTP secret")

// totpModulus keeps the last totpDigits decimal digits of a value.
var totpModulus = uint32(math.Pow10(totpDigits))

// secretEncoding is how a secret is written: upper-case base32 without
// padding, the form authenticator apps take.
var secretEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// TOTPSecret is the key an authenticator app shares with the panel. The zero
// value is not a valid secret; get one from NewTOTPSecret or ParseTOTPSecret.
type TOTPSecret struct {
	key []byte
}

// NewTOTPSecret returns a random secret.
func NewTOTPSecret() TOTPSecret {
	key := make([]byte, totpSecretSize)
	// crypto/rand.Read never returns an error: it crashes the program
	// instead of handing out a weak key.
	_, _ = rand.Read(key)
	return TOTPSecret{key: key}
}

// ParseTOTPSecret reads a secret written by String. Anything else, including
// the same secret in lower case or with spaces, is ErrInvalidTOTPSecret.
func ParseTOTPSecret(s string) (TOTPSecret, error) {
	key, err := secretEncoding.DecodeString(s)
	if err != nil || len(key) != totpSecretSize {
		return TOTPSecret{}, fmt.Errorf("%w: want %d bytes of upper-case base32", ErrInvalidTOTPSecret, totpSecretSize)
	}
	return TOTPSecret{key: key}, nil
}

// String is the secret in base32, as authenticator apps take it.
func (s TOTPSecret) String() string {
	return secretEncoding.EncodeToString(s.key)
}

// VerifyTOTP reports whether code is valid at now and was made after
// lastStep, the step of the last code accepted for this secret (0 if none).
// On success it returns the code's step, which the caller stores as the new
// lastStep, so that no code is accepted twice; on failure it returns 0.
// Anything but the expected digits, of any length, fails the comparison.
// The zero TOTPSecret accepts no code: anyone can compute its codes.
func VerifyTOTP(s TOTPSecret, code string, now time.Time, lastStep int64) (int64, bool) {
	if len(s.key) != totpSecretSize {
		return 0, false
	}
	current := now.Unix() / totpPeriod
	for step := current - totpSkew; step <= current+totpSkew; step++ {
		if step > lastStep && subtle.ConstantTimeCompare([]byte(s.code(step)), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// OTPAuthURI is the link an authenticator app reads from a QR code, naming
// the account and the panel.
func OTPAuthURI(s TOTPSecret, account string) string {
	u := url.URL{
		Scheme: "otpauth",
		Host:   "totp",
		Path:   "/" + totpIssuer + ":" + account,
		RawQuery: url.Values{
			"secret":    {s.String()},
			"issuer":    {totpIssuer},
			"algorithm": {"SHA1"},
			"digits":    {strconv.Itoa(totpDigits)},
			"period":    {strconv.Itoa(totpPeriod)},
		}.Encode(),
	}
	return u.String()
}

// code is the HOTP value (RFC 4226) for step, zero-padded to totpDigits.
func (s TOTPSecret) code(step int64) string {
	mac := hmac.New(sha1.New, s.key)
	_ = binary.Write(mac, binary.BigEndian, step) // a hash.Hash never fails to write
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, value%totpModulus)
}
