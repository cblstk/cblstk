package web

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

var now = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

// sample is a sample taken ago before now.
func sample(ago time.Duration, mib int64, players nodeapi.Players) nodeapi.Sample {
	return nodeapi.Sample{At: now.Add(-ago), RSSBytes: mib << 20, CPUPercent: 12.25, Players: players}
}

func runningStats() panel.ServerStats {
	three := nodeapi.Players{Online: 3, Max: 20, Known: true}
	history := []nodeapi.Sample{
		sample(time.Hour, 1024, nodeapi.Players{Online: 0, Max: 20, Known: true}),
		sample(30*time.Minute, 2048, nodeapi.Players{}),
		sample(0, 1536, three),
	}
	return panel.ServerStats{
		Running:    true,
		Node:       nodeapi.Stats{Sample: history[2], StartedAt: now.Add(-(26*time.Hour + 5*time.Minute)), History: history},
		MonthHours: 12.34,
	}
}

func TestStatsView(t *testing.T) {
	srv := panel.Server{ID: 1, MemLimitMB: 2048}
	v := statsView(srv, runningStats(), nil, now)
	want := map[string][2]string{
		"URL":        {v.URL, "/servers/1/stats"},
		"Memory":     {v.Memory, "1.5 GiB"},
		"CPU":        {v.CPU, "12.2%"},
		"Players":    {v.Players, "3 / 20"},
		"Uptime":     {v.Uptime, "1 d 2 h"},
		"MonthHours": {v.MonthHours, "12.3 h"},
		// Memory over a scale of 2 GiB, the larger of the heap and the most
		// used; the x axis is the last hour, now on the right.
		"MemoryPoints": {v.MemoryPoints, "0.0,20.0 180.0,1.0 360.0,10.5"},
		// Players over 20; the unknown count is left out.
		"PlayersPoints": {v.PlayersPoints, "0.0,39.0 360.0,33.3"},
	}
	for name, got := range want {
		if got[0] != got[1] {
			t.Errorf("%s = %q, want %q", name, got[0], got[1])
		}
	}
	if !v.Running || v.Error != "" {
		t.Errorf("statsView = %+v, want running, no error", v)
	}
}

func TestStatsViewScalesToTheMost(t *testing.T) {
	// More memory than the heap, more players than the maximum: the line
	// stays inside the box.
	st := panel.ServerStats{Running: true, Node: nodeapi.Stats{History: []nodeapi.Sample{
		sample(10*time.Second, 4096, nodeapi.Players{Online: 30, Max: 20, Known: true}),
		sample(0, 2048, nodeapi.Players{Online: 0, Max: 0, Known: true}),
	}}}
	v := statsView(panel.Server{ID: 1, MemLimitMB: 1024}, st, nil, now)
	if v.MemoryPoints != "359.0,1.0 360.0,20.0" || v.PlayersPoints != "359.0,1.0 360.0,39.0" {
		t.Errorf("points = %q and %q, want both scaled to their largest value", v.MemoryPoints, v.PlayersPoints)
	}
}

func TestFormats(t *testing.T) {
	tests := []struct{ got, want string }{
		{formatBytes(512 << 10), "0.5 MiB"},
		{formatBytes(10<<20 - 1), "10.0 MiB"},
		{formatBytes(10 << 20), "10 MiB"},
		{formatBytes(812 << 20), "812 MiB"},
		{formatBytes(1023 << 20), "1023 MiB"},
		{formatBytes(1 << 30), "1.0 GiB"},
		{formatUptime(20 * time.Second), "less than a minute"},
		{formatUptime(time.Minute), "1 min"},
		{formatUptime(5*time.Minute + 59*time.Second), "5 min"},
		{formatUptime(time.Hour), "1 h 0 min"},
		{formatUptime(24 * time.Hour), "1 d 0 h"},
		{formatUptime(2*time.Hour + 5*time.Minute), "2 h 5 min"},
		{formatUptime(49 * time.Hour), "2 d 1 h"},
		{formatUptime(-time.Minute), "less than a minute"},
		{formatPlayers(nodeapi.Players{}), "unknown"},
		{formatPlayers(nodeapi.Players{Online: 0, Max: 20, Known: true}), "0 / 20"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("got %q, want %q", tt.got, tt.want)
		}
	}
}

func TestStatsViewWithoutAProcess(t *testing.T) {
	v := statsView(panel.Server{ID: 2}, panel.ServerStats{MonthHours: 1}, nil, now)
	if v.Running || v.MonthHours != "1.0 h" || v.Memory != "" || v.MemoryPoints != "" {
		t.Errorf("statsView = %+v, want only the hours", v)
	}
	v = statsView(panel.Server{ID: 2}, panel.ServerStats{}, errors.New("broken"), now)
	if v.Error == "" || strings.Contains(v.Error, "broken") || v.URL != "/servers/2/stats" {
		t.Errorf("statsView of a failure = %+v, want a message without the cause, and its URL", v)
	}
}

func TestStatsFragment(t *testing.T) {
	p := demoPanel()
	p.stats = runningStats()
	rec, _ := serve(p, http.MethodGet, "/servers/1/stats", true)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "<html") {
		t.Fatalf("status %d, body %q; want only the fragment", rec.Code, body)
	}
	wantBody(t, body,
		`id="server-stats"`,
		`hx-get="/servers/1/stats" hx-trigger="every 10s"`,
		`data-testid="stats-memory">1.5 GiB</dd>`,
		`data-testid="stats-cpu">12.2%</dd>`,
		`data-testid="stats-players">3 / 20</dd>`,
		`data-testid="stats-month">12.3 h</dd>`,
		`class="sparkline sparkline-memory"`,
		`class="sparkline sparkline-players"`,
		`<polyline points="`,
	)

	p.stats = panel.ServerStats{MonthHours: 2}
	rec, _ = serve(p, http.MethodGet, "/servers/1/stats", true)
	body = rec.Body.String()
	wantBody(t, body, `data-testid="stats-month">2.0 h</dd>`, `data-testid="stats-idle"`)
	if strings.Contains(body, "stats-memory") || strings.Contains(body, "<svg") {
		t.Errorf("stats of a stopped server show a process: %q", body)
	}

	p.statsErr = errors.New("cgroup at /sys/secret is gone")
	rec, logs := serve(p, http.MethodGet, "/servers/1/stats", true)
	body = rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "/sys/secret") || !strings.Contains(logs, "/sys/secret") {
		t.Errorf("a failure: status %d, body %q, logs %q; want a message, the cause only in the log", rec.Code, body, logs)
	}
	wantBody(t, body, `data-testid="stats-error"`)

	if rec, _ := serve(p, http.MethodGet, "/servers/9/stats", true); rec.Code != http.StatusNotFound {
		t.Errorf("stats of an unknown server: status %d, want 404", rec.Code)
	}
}

func TestServerPageShowsStats(t *testing.T) {
	p := demoPanel()
	p.stats = runningStats()
	rec, _ := serve(p, http.MethodGet, "/servers/1", false)
	wantBody(t, rec.Body.String(), `id="server-stats"`, `data-testid="stats-players">3 / 20</dd>`)
}
