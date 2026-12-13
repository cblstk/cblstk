package runner

import (
	"strconv"
	"testing"
)

func TestCgroupLimitMB(t *testing.T) {
	tests := []struct {
		heapMB int
		want   int
	}{
		{heapMB: 1, want: 513},       // the 512 MiB floor
		{heapMB: 512, want: 1024},    // the smallest heap cblstk server add accepts
		{heapMB: 2047, want: 2559},   // a quarter is still under the floor
		{heapMB: 2048, want: 2560},   // a quarter is exactly the floor
		{heapMB: 2052, want: 2565},   // a quarter is over the floor
		{heapMB: 8192, want: 10240},  // a quarter
		{heapMB: 65536, want: 81920}, // the largest heap cblstk server add accepts
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.heapMB), func(t *testing.T) {
			if got := CgroupLimitMB(tt.heapMB); got != tt.want {
				t.Errorf("CgroupLimitMB(%d) = %d, want %d", tt.heapMB, got, tt.want)
			}
		})
	}
}
