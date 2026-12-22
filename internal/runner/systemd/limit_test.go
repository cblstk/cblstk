package systemd

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestParseLimit(t *testing.T) {
	tests := []struct {
		give   string
		want   Limit
		wantOK bool
	}{
		{give: "1-2560", want: Limit{ID: 1, MB: 2560}, wantOK: true},
		{give: "1-1", want: Limit{ID: 1, MB: 1}, wantOK: true},
		{give: "9223372036854775807-2147483647", want: Limit{ID: 9223372036854775807, MB: 2147483647}, wantOK: true},
		{give: ""},
		{give: "-"},
		{give: "1"},
		{give: "1-"},
		{give: "-2560"},
		{give: "0-2560"},
		{give: "1-0"},
		{give: "-1-2560"},
		{give: "1--2560"},
		{give: "+1-2560"},
		{give: "1-+2560"},
		{give: "01-2560"},
		{give: "1-02560"},
		{give: "1-2560-1"},
		{give: "1-2560M"},
		{give: "1-0x10"},
		{give: "1-2_560"},
		{give: " 1-2560"},
		{give: "1-2560\n"},
		{give: "9223372036854775808-2560"},
		{give: "1-2147483648"},
	}
	for _, tt := range tests {
		got, err := ParseLimit(tt.give)
		if got != tt.want || (err == nil) != tt.wantOK {
			t.Errorf("ParseLimit(%q) = %+v, %v; want %+v, ok %t", tt.give, got, err, tt.want, tt.wantOK)
		}
	}
}

func TestLimitUnitName(t *testing.T) {
	if got := (Limit{ID: 12, MB: 2560}).UnitName(); got != "cblstk-limit@12-2560.service" {
		t.Errorf("UnitName = %q", got)
	}
}

func TestApplyLimit(t *testing.T) {
	tests := []struct {
		mode Mode
		want []string
	}{
		{mode: ModeSystem, want: []string{"set-property", "--runtime", "cblstk-server@3.service", "MemoryMax=1024M", "MemorySwapMax=0"}},
		{mode: ModeUser, want: []string{"--user", "set-property", "--runtime", "cblstk-server@3.service", "MemoryMax=1024M", "MemorySwapMax=0"}},
	}
	for _, tt := range tests {
		var got []string
		r := &Runner{Mode: tt.mode, Systemctl: func(_ context.Context, args ...string) (string, error) {
			got = args
			return "", nil
		}}
		if err := r.ApplyLimit(t.Context(), Limit{ID: 3, MB: 1024}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("mode %d: systemctl %q, want %q", tt.mode, got, tt.want)
		}
	}
}

func TestApplyLimitFails(t *testing.T) {
	denied := errors.New("Access denied")
	r := &Runner{Mode: ModeSystem, Systemctl: func(context.Context, ...string) (string, error) { return "", denied }}
	if err := r.ApplyLimit(t.Context(), Limit{ID: 3, MB: 1024}); !errors.Is(err, denied) {
		t.Errorf("ApplyLimit = %v, want systemctl's error", err)
	}
}
