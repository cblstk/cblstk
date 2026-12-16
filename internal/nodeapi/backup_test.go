package nodeapi

import (
	"errors"
	"testing"
	"time"
)

func TestParseBackupName(t *testing.T) {
	tests := []struct {
		give     string
		wantAt   time.Time
		wantKind BackupKind
	}{
		{give: "20261215T103000Z-manual", wantAt: time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC), wantKind: BackupManual},
		{give: "20270101T000000Z-auto", wantAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), wantKind: BackupAuto},
	}
	for _, tt := range tests {
		t.Run(tt.give, func(t *testing.T) {
			got, err := ParseBackupName(tt.give)
			if err != nil {
				t.Fatalf("ParseBackupName: %v", err)
			}
			if !got.At().Equal(tt.wantAt) || got.Kind() != tt.wantKind || got.String() != tt.give {
				t.Errorf("ParseBackupName = %v at %v, %v; want %v, %v", got, got.At(), got.Kind(), tt.wantAt, tt.wantKind)
			}
		})
	}
}

func TestParseBackupNameRefuses(t *testing.T) {
	for _, give := range []string{
		"",
		"../x",
		"20261215T103000Z-manual/../../etc",
		"20261215T103000Z-manual.tar.gz",
		"20261215T103000Z-Manual",
		"20261215T103000Z-hourly",
		"20261215T103000-manual",
		"20261215 103000Z-manual",
		"2026121T103000Z-manual",
		"20261315T103000Z-manual", // month 13
		"20261215T253000Z-auto",   // hour 25
		" 20261215T103000Z-manual",
		"20261215T103000Z-manual\n",
		"２0261215T103000Z-manual", // a fullwidth digit
	} {
		t.Run(give, func(t *testing.T) {
			if got, err := ParseBackupName(give); !errors.Is(err, ErrInvalidBackupName) {
				t.Errorf("ParseBackupName(%q) = %v, %v; want ErrInvalidBackupName", give, got, err)
			}
		})
	}
}

func TestNewBackupName(t *testing.T) {
	at := time.Date(2026, 12, 15, 11, 30, 0, 999_000_000, time.FixedZone("CET", 3600))

	name := NewBackupName(at, BackupAuto)

	if got := name.String(); got != "20261215T103000Z-auto" {
		t.Errorf("String = %q, want the UTC second and the kind", got)
	}
	parsed, err := ParseBackupName(name.String())
	if err != nil || parsed != name {
		t.Errorf("ParseBackupName(%q) = %v, %v; want the same name back", name, parsed, err)
	}
}

func TestBackupKindString(t *testing.T) {
	tests := []struct {
		give BackupKind
		want string
	}{
		{give: BackupManual, want: "manual"},
		{give: BackupAuto, want: "auto"},
		{give: BackupKind(0), want: "BackupKind(0)"},
	}
	for _, tt := range tests {
		if got := tt.give.String(); got != tt.want {
			t.Errorf("BackupKind(%d).String() = %q, want %q", tt.give, got, tt.want)
		}
	}
}

func TestStateBackupAndRestore(t *testing.T) {
	tests := []struct {
		state       State
		wantBackUp  bool
		wantRestore bool
	}{
		{state: StateStopped, wantBackUp: true, wantRestore: true},
		{state: StateCrashed, wantBackUp: true, wantRestore: true},
		{state: StateSleeping, wantBackUp: true, wantRestore: true},
		{state: StateRunning, wantBackUp: true, wantRestore: false},
		{state: StateStarting},
		{state: StateStopping},
		{state: "bogus"},
	}
	for _, tt := range tests {
		if got := tt.state.CanBackUp(); got != tt.wantBackUp {
			t.Errorf("%q.CanBackUp() = %t, want %t", tt.state, got, tt.wantBackUp)
		}
		if got := tt.state.CanRestore(); got != tt.wantRestore {
			t.Errorf("%q.CanRestore() = %t, want %t", tt.state, got, tt.wantRestore)
		}
	}
}
