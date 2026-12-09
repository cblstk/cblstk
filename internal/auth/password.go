package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Password rules (NIST SP 800-63B): length only, counted in characters.
const (
	MinPasswordLength = 12
	MaxPasswordLength = 256
)

// Stored hashes are PHC strings:
// $argon2id$v=19$m=<KiB>,t=<passes>,p=<lanes>$<salt>$<key>, base64 without
// padding. Verify reads the parameters from the string, within these bounds,
// so a hash made with other parameters still verifies.
const (
	saltSize       = 16 // bytes
	keySize        = 32 // bytes
	minEncodedSize = 16 // bytes, for a stored salt or key
	maxEncodedSize = 64
	maxTime        = 64
	maxMemory      = 1 << 20 // KiB: 1 GiB
	paramsFormat   = "m=%d,t=%d,p=%d"
)

var (
	// ErrMalformedHash means a stored hash is not an argon2id PHC string
	// within the bounds Verify accepts.
	ErrMalformedHash = errors.New("malformed password hash")
	// ErrPasswordRules means a new password breaks the length rules.
	ErrPasswordRules = fmt.Errorf("a password needs %d to %d characters", MinPasswordLength, MaxPasswordLength)
)

// defaultParams is RFC 9106's second recommendation, for machines that
// cannot spare 2 GiB per hash: 64 MiB, 3 passes, 4 lanes.
var defaultParams = argonParams{time: 3, memory: 64 * 1024, threads: 4}

var b64 = base64.RawStdEncoding.Strict()

type argonParams struct {
	time    uint32
	memory  uint32 // KiB
	threads uint8
}

// Hasher hashes and verifies passwords with argon2id. Each hash takes
// defaultParams.memory, so at most a fixed number run at once; the others
// wait for a free slot.
type Hasher struct {
	params argonParams
	slots  chan struct{}
}

// NewHasher returns a Hasher that runs at most concurrent hashes at once
// (at least one).
func NewHasher(concurrent int) *Hasher {
	return newHasher(concurrent, defaultParams)
}

func newHasher(concurrent int, p argonParams) *Hasher {
	return &Hasher{params: p, slots: make(chan struct{}, max(1, concurrent))}
}

// Hash returns a PHC string for password with a fresh random salt. It
// waits for a free slot until ctx ends. It does not check the password
// rules; see CheckPassword.
func (h *Hasher) Hash(ctx context.Context, password string) (string, error) {
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	defer h.release()
	salt := make([]byte, saltSize)
	_, _ = rand.Read(salt) // never fails: crypto/rand crashes the program instead
	p := h.params
	key := argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, keySize)
	return fmt.Sprintf("$argon2id$v=%d$"+paramsFormat+"$%s$%s",
		argon2.Version, p.memory, p.time, p.threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// Verify reports whether password matches hash, a string from Hash, using
// the parameters stored in it. A malformed hash is ErrMalformedHash. It
// waits for a free slot until ctx ends.
func (h *Hasher) Verify(ctx context.Context, hash, password string) (bool, error) {
	p, salt, key, err := parseHash(hash)
	if err != nil {
		return false, err
	}
	if err := h.acquire(ctx); err != nil {
		return false, err
	}
	defer h.release()
	got := argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, uint32(len(key)))
	return subtle.ConstantTimeCompare(got, key) == 1, nil
}

// CheckPassword reports ErrPasswordRules unless password is valid UTF-8 of
// MinPasswordLength to MaxPasswordLength characters.
func CheckPassword(password string) error {
	n := utf8.RuneCountInString(password)
	if !utf8.ValidString(password) || n < MinPasswordLength || n > MaxPasswordLength {
		return ErrPasswordRules
	}
	return nil
}

func (h *Hasher) acquire(ctx context.Context) error {
	select {
	case h.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait to hash a password: %w", ctx.Err())
	}
}

func (h *Hasher) release() { <-h.slots }

// parseHash splits a PHC string into checked parameters, salt and key, so
// argon2 never sees a value it would panic on.
func parseHash(hash string) (argonParams, []byte, []byte, error) {
	fields := strings.Split(hash, "$")
	if len(fields) != 6 || fields[0] != "" || fields[1] != "argon2id" ||
		fields[2] != "v="+strconv.Itoa(argon2.Version) {
		return argonParams{}, nil, nil, fmt.Errorf("%w: not an argon2id v=%d PHC string", ErrMalformedHash, argon2.Version)
	}
	p, err := parseParams(fields[3])
	if err != nil {
		return argonParams{}, nil, nil, err
	}
	salt, errSalt := decodeField(fields[4])
	key, errKey := decodeField(fields[5])
	if err := errors.Join(errSalt, errKey); err != nil {
		return argonParams{}, nil, nil, err
	}
	return p, salt, key, nil
}

// parseParams reads paramsFormat within bounds. Only the exact string
// Hash writes reads back unchanged, so a value Sscanf could not read, a
// leading zero, a sign or trailing text fails the comparison.
func parseParams(s string) (argonParams, error) {
	var m, t, threads uint64
	_, _ = fmt.Sscanf(s, paramsFormat, &m, &t, &threads) // checked by the comparison
	if s != fmt.Sprintf(paramsFormat, m, t, threads) || !inBounds(m, t, threads) {
		return argonParams{}, fmt.Errorf("%w: parameters %q", ErrMalformedHash, s)
	}
	return argonParams{time: uint32(t), memory: uint32(m), threads: uint8(threads)}, nil
}

// inBounds reports whether argon2 accepts the parameters without panicking
// and they cost at most maxTime passes and maxMemory.
func inBounds(memory, time, threads uint64) bool {
	return time >= 1 && time <= maxTime &&
		threads >= 1 && threads <= 255 &&
		memory >= 8*threads && memory <= maxMemory
}

func decodeField(s string) ([]byte, error) {
	b, err := b64.DecodeString(s)
	if err != nil || len(b) < minEncodedSize || len(b) > maxEncodedSize {
		return nil, fmt.Errorf("%w: salt or key", ErrMalformedHash)
	}
	return b, nil
}
