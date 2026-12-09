package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"
)

// cheap are fast parameters, so tests that are not about the production
// cost do not spend 64 MiB and three passes on every hash.
var cheap = argonParams{time: 1, memory: 64, threads: 1}

func TestHasher_DefaultParameters(t *testing.T) {
	h := NewHasher(1)
	hash, err := h.Hash(t.Context(), "correct horse battery")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	// RFC 9106 second recommendation: 64 MiB, 3 passes, 4 lanes.
	if want := "$argon2id$v=19$m=65536,t=3,p=4$"; !strings.HasPrefix(hash, want) {
		t.Errorf("Hash = %s, want prefix %s", hash, want)
	}
	if ok, err := h.Verify(t.Context(), hash, "correct horse battery"); !ok || err != nil {
		t.Errorf("Verify(own hash) = %v, %v; want true, nil", ok, err)
	}
}

func TestHasher_Verify(t *testing.T) {
	h := newHasher(1, cheap)
	hash, err := h.Hash(t.Context(), "correct horse battery")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	tests := []struct {
		name     string
		givePass string
		wantOK   bool
	}{
		{name: "same password", givePass: "correct horse battery", wantOK: true},
		{name: "other password", givePass: "correct horse battery!", wantOK: false},
		{name: "empty", givePass: "", wantOK: false},
		{name: "different case", givePass: "Correct horse battery", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, err := h.Verify(t.Context(), hash, tt.givePass)
			if err != nil || ok != tt.wantOK {
				t.Errorf("Verify(%q) = %v, %v; want %v, nil", tt.givePass, ok, err, tt.wantOK)
			}
		})
	}
}

func TestHasher_HashesAreSalted(t *testing.T) {
	h := newHasher(1, cheap)
	a, errA := h.Hash(t.Context(), "correct horse battery")
	b, errB := h.Hash(t.Context(), "correct horse battery")
	if errA != nil || errB != nil {
		t.Fatalf("Hash: %v, %v", errA, errB)
	}
	if a == b {
		t.Errorf("two hashes of one password are equal: %s", a)
	}
}

// TestHasher_VerifyUsesStoredParameters checks a hash made elsewhere with
// other parameters, so changing the defaults never locks out old accounts.
func TestHasher_VerifyUsesStoredParameters(t *testing.T) {
	salt := []byte("0123456789abcdef")
	key := argon2.IDKey([]byte("hunter2hunter2"), salt, 2, 32, 2, 32)
	b64 := base64.RawStdEncoding
	hash := "$argon2id$v=19$m=32,t=2,p=2$" + b64.EncodeToString(salt) + "$" + b64.EncodeToString(key)

	h := newHasher(1, cheap)
	if ok, err := h.Verify(t.Context(), hash, "hunter2hunter2"); !ok || err != nil {
		t.Errorf("Verify(m=32,t=2,p=2 hash) = %v, %v; want true, nil", ok, err)
	}
	if ok, err := h.Verify(t.Context(), hash, "hunter2hunter3"); ok || err != nil {
		t.Errorf("Verify(wrong password) = %v, %v; want false, nil", ok, err)
	}
}

func TestHasher_VerifyRejectsMalformed(t *testing.T) {
	const salt, key = "MDEyMzQ1Njc4OWFiY2RlZg", "YWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWE"
	tests := []struct {
		name string
		give string
	}{
		{name: "empty", give: ""},
		{name: "argon2i", give: "$argon2i$v=19$m=64,t=1,p=1$" + salt + "$" + key},
		{name: "old version", give: "$argon2id$v=16$m=64,t=1,p=1$" + salt + "$" + key},
		{name: "no version", give: "$argon2id$m=64,t=1,p=1$" + salt + "$" + key},
		{name: "missing key", give: "$argon2id$v=19$m=64,t=1,p=1$" + salt},
		{name: "extra field", give: "$argon2id$v=19$m=64,t=1,p=1$" + salt + "$" + key + "$x"},
		{name: "text before", give: "x$argon2id$v=19$m=64,t=1,p=1$" + salt + "$" + key},
		{name: "zero time", give: "$argon2id$v=19$m=64,t=0,p=1$" + salt + "$" + key},
		{name: "zero threads", give: "$argon2id$v=19$m=64,t=1,p=0$" + salt + "$" + key},
		{name: "too many threads", give: "$argon2id$v=19$m=4096,t=1,p=256$" + salt + "$" + key},
		{name: "memory below 8 per thread", give: "$argon2id$v=19$m=15,t=1,p=2$" + salt + "$" + key},
		{name: "memory above 1 GiB", give: "$argon2id$v=19$m=1048577,t=1,p=1$" + salt + "$" + key},
		{name: "time above 64", give: "$argon2id$v=19$m=64,t=65,p=1$" + salt + "$" + key},
		{name: "parameters out of order", give: "$argon2id$v=19$t=1,m=64,p=1$" + salt + "$" + key},
		{name: "parameter missing", give: "$argon2id$v=19$m=64,t=1$" + salt + "$" + key},
		{name: "parameter not a number", give: "$argon2id$v=19$m=64,t=x,p=1$" + salt + "$" + key},
		{name: "negative parameter", give: "$argon2id$v=19$m=64,t=-1,p=1$" + salt + "$" + key},
		{name: "salt not base64", give: "$argon2id$v=19$m=64,t=1,p=1$!!!!$" + key},
		{name: "key not base64", give: "$argon2id$v=19$m=64,t=1,p=1$" + salt + "$!!!!"},
		{name: "short salt", give: "$argon2id$v=19$m=64,t=1,p=1$MDEyMzQ1Njc$" + key},
		{name: "short key", give: "$argon2id$v=19$m=64,t=1,p=1$" + salt + "$YWFhYWFhYWFhYWFhYWE"},
		{name: "65-byte salt", give: "$argon2id$v=19$m=64,t=1,p=1$" + strings.Repeat("A", 87) + "$" + key},
		{name: "leading zero", give: "$argon2id$v=19$m=064,t=1,p=1$" + salt + "$" + key},
		{name: "plus sign", give: "$argon2id$v=19$m=64,t=+1,p=1$" + salt + "$" + key},
		{name: "trailing parameter", give: "$argon2id$v=19$m=64,t=1,p=1,x=1$" + salt + "$" + key},
		{name: "padded base64", give: "$argon2id$v=19$m=64,t=1,p=1$" + salt + "==$" + key},
	}
	h := newHasher(1, cheap)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, err := h.Verify(t.Context(), tt.give, "whatever password")
			if ok || !errors.Is(err, ErrMalformedHash) {
				t.Errorf("Verify(%q) = %v, %v; want false, ErrMalformedHash", tt.give, ok, err)
			}
		})
	}
}

// TestParseHash_AcceptsBounds checks the largest and smallest values Verify
// accepts without running argon2, which would take up to 1 GiB here.
func TestParseHash_AcceptsBounds(t *testing.T) {
	salt16, key64 := strings.Repeat("A", 22), strings.Repeat("A", 86) // 16 and 64 bytes
	tests := []struct {
		name       string
		giveParams string
		want       argonParams
	}{
		{name: "least", giveParams: "m=8,t=1,p=1", want: argonParams{memory: 8, time: 1, threads: 1}},
		{name: "most time", giveParams: "m=64,t=64,p=1", want: argonParams{memory: 64, time: 64, threads: 1}},
		{name: "most threads", giveParams: "m=2040,t=1,p=255", want: argonParams{memory: 2040, time: 1, threads: 255}},
		{name: "memory 8 per thread", giveParams: "m=16,t=1,p=2", want: argonParams{memory: 16, time: 1, threads: 2}},
		{name: "most memory", giveParams: "m=1048576,t=1,p=1", want: argonParams{memory: 1 << 20, time: 1, threads: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, salt, key, err := parseHash("$argon2id$v=19$" + tt.giveParams + "$" + salt16 + "$" + key64)
			if err != nil || p != tt.want || len(salt) != 16 || len(key) != 64 {
				t.Errorf("parseHash(%s) = %+v, %d-byte salt, %d-byte key, %v; want %+v, 16, 64, nil",
					tt.giveParams, p, len(salt), len(key), err, tt.want)
			}
		})
	}
}

func TestNewHasher_AtLeastOneSlot(t *testing.T) {
	// With no slot every hash would wait forever; the deadline turns that
	// into a failure instead of a hung test.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	h := NewHasher(0)
	h.params = cheap
	if _, err := h.Hash(ctx, "correct horse battery"); err != nil {
		t.Errorf("NewHasher(0).Hash: %v", err)
	}
}

func TestHasher_WaitsForASlot(t *testing.T) {
	h := newHasher(1, cheap)
	h.slots <- struct{}{} // another hash holds the only slot
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if hash, err := h.Hash(ctx, "correct horse battery"); !errors.Is(err, context.Canceled) {
		t.Errorf("Hash with no free slot and a canceled context = %q, %v; want context.Canceled", hash, err)
	}
	if ok, err := h.Verify(ctx, "$argon2id$v=19$m=64,t=1,p=1$MDEyMzQ1Njc4OWFiY2RlZg$YWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWE", "x"); ok || !errors.Is(err, context.Canceled) {
		t.Errorf("Verify with no free slot and a canceled context = %v, %v; want false, context.Canceled", ok, err)
	}

	<-h.slots // the other hash finishes
	if _, err := h.Hash(t.Context(), "correct horse battery"); err != nil {
		t.Errorf("Hash once the slot is free: %v", err)
	}
	if len(h.slots) != 0 {
		t.Errorf("Hash kept its slot: %d of 1 slots taken after it returned", len(h.slots))
	}
}

func TestCheckPassword(t *testing.T) {
	tests := []struct {
		name    string
		give    string
		wantErr bool
	}{
		{name: "11 characters", give: strings.Repeat("a", 11), wantErr: true},
		{name: "12 characters", give: strings.Repeat("a", 12), wantErr: false},
		{name: "256 characters", give: strings.Repeat("a", 256), wantErr: false},
		{name: "257 characters", give: strings.Repeat("a", 257), wantErr: true},
		{name: "12 multi-byte characters", give: strings.Repeat("ü", 12), wantErr: false},
		{name: "6 multi-byte characters in 12 bytes", give: strings.Repeat("ü", 6), wantErr: true},
		{name: "256 multi-byte characters", give: strings.Repeat("ü", 256), wantErr: false},
		{name: "invalid UTF-8", give: strings.Repeat("a", 12) + "\xff", wantErr: true},
		{name: "spaces count", give: "correct horse battery", wantErr: false},
		{name: "empty", give: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckPassword(tt.give)
			if tt.wantErr != errors.Is(err, ErrPasswordRules) || (!tt.wantErr && err != nil) {
				t.Errorf("CheckPassword(%d bytes) = %v, want error %v", len(tt.give), err, tt.wantErr)
			}
		})
	}
}
