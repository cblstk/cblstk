package auth

import (
	"encoding/hex"
	"regexp"
	"strings"
	"testing"
)

func TestNewRecoveryCodes(t *testing.T) {
	codes := NewRecoveryCodes()
	if len(codes) != 10 {
		t.Fatalf("%d codes, want 10", len(codes))
	}
	shape := regexp.MustCompile(`^[A-Z2-7]{4}(-[A-Z2-7]{4}){3}$`)
	seen := map[string]bool{}
	for _, c := range codes {
		if !shape.MatchString(c.String()) {
			t.Errorf("code %q, want four groups of four base32 characters", c)
		}
		if back, ok := ParseRecoveryCode(c.String()); !ok || back != c {
			t.Errorf("ParseRecoveryCode(%q) = %q, %v; want the same code", c, back, ok)
		}
		seen[c.String()] = true
	}
	if len(seen) != 10 {
		t.Errorf("%d different codes, want 10", len(seen))
	}
}

func TestParseRecoveryCode(t *testing.T) {
	const want = "GEZD-GNBV-GY3T-QOJQ" // base32 of "1234567890"
	tests := []struct {
		name   string
		give   string
		wantOK bool
	}{
		{name: "as shown", give: want, wantOK: true},
		{name: "without dashes", give: "GEZDGNBVGY3TQOJQ", wantOK: true},
		{name: "lower case", give: "gezd-gnbv-gy3t-qojq", wantOK: true},
		{name: "spaces around and between", give: " gezd gnbv gy3t qojq ", wantOK: true},
		{name: "nothing", give: ""},
		{name: "a code from the app", give: "050471"},
		{name: "one character short", give: "GEZD-GNBV-GY3T-QOJ"},
		{name: "one character more", give: want + "A"},
		{name: "two codes", give: want + want},
		{name: "not base32", give: "GEZD-GNBV-GY3T-QOJ1"},
		{name: "a line break for a character", give: "GEZD-GNBV-GY3T-QOJ\n"},
		{name: "padding", give: "GEZD-GNBV-GY3T-QOJ="},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseRecoveryCode(tt.give)
			if ok != tt.wantOK {
				t.Fatalf("ParseRecoveryCode(%q): %v, want %v", tt.give, ok, tt.wantOK)
			}
			if ok && got.String() != want {
				t.Errorf("ParseRecoveryCode(%q) = %s, want %s", tt.give, got, want)
			}
		})
	}
}

func TestRecoveryCode_Hash(t *testing.T) {
	code, ok := ParseRecoveryCode("GEZD-GNBV-GY3T-QOJQ")
	if !ok {
		t.Fatal("the code does not parse")
	}
	// The SHA-256 of "1234567890".
	const want = "c775e7b757ede630cd0aa1113bd102661ab38829ca52a6422ab782862f268646"
	if got := hex.EncodeToString(code.Hash()); got != want {
		t.Errorf("Hash() = %s, want %s", got, want)
	}
	if strings.Contains(string(code.Hash()), "1234567890") {
		t.Error("the hash holds the code")
	}
}
