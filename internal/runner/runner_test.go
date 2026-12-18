package runner

import (
	"errors"
	"testing"
)

func TestCheckPort(t *testing.T) {
	tests := []struct {
		port int
		ok   bool
	}{
		{port: 0}, {port: 1, ok: true}, {port: 25565, ok: true}, {port: 65535, ok: true}, {port: 65536}, {port: -1},
	}
	for _, tt := range tests {
		err := CheckPort(tt.port)
		if (err == nil) != tt.ok || (err != nil && !errors.Is(err, ErrInvalidSpec)) {
			t.Errorf("CheckPort(%d) = %v, want ok %t, else ErrInvalidSpec", tt.port, err, tt.ok)
		}
	}
}
