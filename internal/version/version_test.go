package version

import (
	"runtime/debug"
	"testing"
)

func TestFromBuildInfo(t *testing.T) {
	tests := []struct {
		name string
		give *debug.BuildInfo
		want string
	}{
		{
			name: "no build info",
			give: nil,
			want: "cblstk dev",
		},
		{
			name: "devel build without vcs",
			give: &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}},
			want: "cblstk dev",
		},
		{
			name: "tagged clean build",
			give: &debug.BuildInfo{
				Main: debug.Module{Version: "v0.1.0"},
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "0123456789abcdef0123456789abcdef01234567"},
					{Key: "vcs.time", Value: "2026-12-08T22:00:00Z"},
					{Key: "vcs.modified", Value: "false"},
				},
			},
			want: "cblstk v0.1.0 (commit 0123456789ab, built from 2026-12-08T22:00:00Z)",
		},
		{
			name: "untagged dirty build",
			give: &debug.BuildInfo{
				Main: debug.Module{Version: "v0.0.0-20261208220000-0123456789ab+dirty"},
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "0123456789abcdef0123456789abcdef01234567"},
					{Key: "vcs.time", Value: "2026-12-08T22:00:00Z"},
					{Key: "vcs.modified", Value: "true"},
				},
			},
			want: "cblstk v0.0.0-20261208220000-0123456789ab+dirty (commit 0123456789ab-dirty, built from 2026-12-08T22:00:00Z)",
		},
		{
			name: "short revision is kept whole",
			give: &debug.BuildInfo{
				Main:     debug.Module{Version: "v0.1.0"},
				Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abc123"}},
			},
			want: "cblstk v0.1.0 (commit abc123)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := fromBuildInfo(tt.give).String()
			if got != tt.want {
				t.Errorf("fromBuildInfo().String() = %q, want %q", got, tt.want)
			}
		})
	}
}
