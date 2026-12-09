package auth

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

// rfcSecret is the SHA-1 seed of RFC 6238 appendix B: "12345678901234567890".
func rfcSecret(t *testing.T) TOTPSecret {
	t.Helper()
	s, err := ParseTOTPSecret("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ")
	if err != nil {
		t.Fatalf("parse RFC secret: %v", err)
	}
	return s
}

func TestVerifyTOTP_RFC6238Vectors(t *testing.T) {
	secret := rfcSecret(t)
	// RFC 6238 appendix B, SHA-1 column; a 6-digit code is the last 6 of the 8.
	tests := []struct {
		giveUnix int64
		giveCode string
	}{
		{giveUnix: 59, giveCode: "287082"},
		{giveUnix: 1111111109, giveCode: "081804"},
		{giveUnix: 1111111111, giveCode: "050471"},
		{giveUnix: 1234567890, giveCode: "005924"},
		{giveUnix: 2000000000, giveCode: "279037"},
		{giveUnix: 20000000000, giveCode: "353130"},
	}
	for _, tt := range tests {
		t.Run(tt.giveCode, func(t *testing.T) {
			step, ok := VerifyTOTP(secret, tt.giveCode, time.Unix(tt.giveUnix, 0), 0)
			if !ok || step != tt.giveUnix/30 {
				t.Errorf("VerifyTOTP(%s at %d) = %d, %v; want %d, true", tt.giveCode, tt.giveUnix, step, ok, tt.giveUnix/30)
			}
		})
	}
}

func TestVerifyTOTP_Window(t *testing.T) {
	secret := rfcSecret(t)
	const code = "050471" // valid for step 37037037, 1111111110 to 1111111139
	tests := []struct {
		name     string
		giveUnix int64
		wantOK   bool
	}{
		{name: "same step", giveUnix: 1111111111, wantOK: true},
		{name: "one step later", giveUnix: 1111111111 + 30, wantOK: true},
		{name: "one step earlier", giveUnix: 1111111111 - 30, wantOK: true},
		{name: "two steps later", giveUnix: 1111111111 + 60, wantOK: false},
		{name: "two steps earlier", giveUnix: 1111111111 - 60, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			step, ok := VerifyTOTP(secret, code, time.Unix(tt.giveUnix, 0), 0)
			wantStep := int64(0)
			if tt.wantOK {
				wantStep = 37037037 // the code's own step, whichever step now is in
			}
			if ok != tt.wantOK || step != wantStep {
				t.Errorf("VerifyTOTP at %d = %d, %v; want %d, %v", tt.giveUnix, step, ok, wantStep, tt.wantOK)
			}
		})
	}
}

func TestVerifyTOTP_Replay(t *testing.T) {
	secret := rfcSecret(t)
	now := time.Unix(1111111111, 0)
	tests := []struct {
		name         string
		giveLastStep int64
		wantOK       bool
	}{
		{name: "never used", giveLastStep: 0, wantOK: true},
		{name: "earlier step used", giveLastStep: 37037036, wantOK: true},
		{name: "this step used", giveLastStep: 37037037, wantOK: false},
		{name: "later step used", giveLastStep: 37037038, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			step, ok := VerifyTOTP(secret, "050471", now, tt.giveLastStep)
			wantStep := int64(0)
			if tt.wantOK {
				wantStep = 37037037
			}
			if ok != tt.wantOK || step != wantStep {
				t.Errorf("VerifyTOTP after step %d = %d, %v; want %d, %v", tt.giveLastStep, step, ok, wantStep, tt.wantOK)
			}
		})
	}
}

func TestVerifyTOTP_RejectsBadCodes(t *testing.T) {
	secret := rfcSecret(t)
	now := time.Unix(1111111111, 0)
	for _, code := range []string{"", "05047", "0504710", "05047a", " 050471", "050471 ", "050472", "٠٥٠٤٧١"} {
		t.Run(code, func(t *testing.T) {
			if step, ok := VerifyTOTP(secret, code, now, 0); ok || step != 0 {
				t.Errorf("VerifyTOTP(%q) = %d, %v; want 0, false", code, step, ok)
			}
		})
	}
}

func TestVerifyTOTP_ZeroSecretAcceptsNothing(t *testing.T) {
	// Anyone can compute codes for an empty HMAC key, so a secret that was
	// never set (say, a NULL column read carelessly) must not verify.
	var empty TOTPSecret
	now := time.Unix(1111111111, 0)
	code := empty.code(now.Unix() / 30)
	if step, ok := VerifyTOTP(empty, code, now, 0); ok || step != 0 {
		t.Errorf("VerifyTOTP with the zero secret = %d, %v; want 0, false", step, ok)
	}
}

func TestNewTOTPSecret(t *testing.T) {
	a, b := NewTOTPSecret(), NewTOTPSecret()
	if a.String() == b.String() {
		t.Fatalf("two new secrets are equal: %s", a)
	}
	if len(a.String()) != 32 {
		t.Errorf("secret %q has %d characters, want 32 (20 bytes of base32)", a, len(a.String()))
	}
	back, err := ParseTOTPSecret(a.String())
	if err != nil || back.String() != a.String() {
		t.Errorf("ParseTOTPSecret(%s) = %s, %v; want the same secret", a, back, err)
	}
}

func TestParseTOTPSecret_Rejects(t *testing.T) {
	tests := []struct {
		name string
		give string
	}{
		{name: "empty", give: ""},
		{name: "too short", give: "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOI"},
		{name: "too long", give: "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQGE"},
		{name: "16 bytes", give: "GEZDGNBVGY3TQOJQGEZDGNBVGY"},
		{name: "lower case", give: "gezdgnbvgy3tqojqgezdgnbvgy3tqojq"},
		{name: "padding", give: "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ===="},
		{name: "not base32", give: "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJ1"},
		{name: "spaces", give: "GEZD GNBV GY3T QOJQ GEZD GNBV GY3T QOJQ"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if s, err := ParseTOTPSecret(tt.give); !errors.Is(err, ErrInvalidTOTPSecret) {
				t.Errorf("ParseTOTPSecret(%q) = %s, %v; want ErrInvalidTOTPSecret", tt.give, s, err)
			}
		})
	}
}

func TestOTPAuthURI(t *testing.T) {
	secret := rfcSecret(t)
	u, err := url.Parse(OTPAuthURI(secret, "alice"))
	if err != nil {
		t.Fatalf("OTPAuthURI is not a URL: %v", err)
	}
	if u.Scheme != "otpauth" || u.Host != "totp" || u.Path != "/Cobblestack:alice" {
		t.Errorf("OTPAuthURI = %s, want otpauth://totp/Cobblestack:alice?...", u)
	}
	want := url.Values{
		"secret": {secret.String()}, "issuer": {"Cobblestack"},
		"algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"},
	}
	if got := u.Query(); got.Encode() != want.Encode() {
		t.Errorf("OTPAuthURI query = %s, want %s", got.Encode(), want.Encode())
	}
	if strings.Contains(OTPAuthURI(secret, "a b"), " ") {
		t.Errorf("OTPAuthURI leaves a space in the account name unescaped")
	}
}
