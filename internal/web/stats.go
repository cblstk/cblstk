package web

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// The sparklines' box: the last hour across, the value up, with a pixel's
// margin so the line is never cut by the edge.
const (
	sparkWidth  = 360.0
	sparkHeight = 40.0
	sparkMargin = 1.0
	sparkInner  = sparkHeight - 2*sparkMargin // the height a line may use
	sparkSpan   = time.Hour
)

func (p *pages) serverStats(w http.ResponseWriter, r *http.Request) {
	if srv, ok := p.server(w, r); ok {
		p.render(w, r, templates.Stats(p.stats(r, srv)))
	}
}

// stats reads srv's stats for the user of r. A failure shows as a message;
// its cause goes to the log.
func (p *pages) stats(r *http.Request, srv panel.Server) templates.StatsView {
	st, err := p.panel.Stats(r.Context(), actor(r), srv.ID)
	if err != nil {
		p.log.Warn("server stats", "server_id", srv.ID, "err", err)
	}
	return statsView(srv, st, err, time.Now())
}

// statsView is srv's stats block at now, or its failure if err is set.
func statsView(srv panel.Server, st panel.ServerStats, err error, now time.Time) templates.StatsView {
	v := templates.StatsView{URL: serverURL(srv.ID) + "/stats"}
	if err != nil {
		v.Error = "Stats are not available right now."
		return v
	}
	v.MonthHours = fmt.Sprintf("%.1f h", st.MonthHours)
	if !st.Running {
		return v
	}
	n := st.Node
	v.Running = true
	v.Memory = formatBytes(n.RSSBytes)
	v.CPU = fmt.Sprintf("%.1f%%", n.CPUPercent)
	v.Players = formatPlayers(n.Players)
	v.Uptime = formatUptime(now.Sub(n.StartedAt))
	v.MemoryPoints = memoryPoints(n.History, int64(srv.MemLimitMB)<<20, now)
	v.PlayersPoints = playersPoints(n.History, now)
	return v
}

// memoryPoints draws the memory of history, over the larger of the heap
// and the most used.
func memoryPoints(history []nodeapi.Sample, heap int64, now time.Time) string {
	scale := float64(heap)
	for _, s := range history {
		scale = max(scale, float64(s.RSSBytes))
	}
	var pts []string
	for _, s := range history {
		pts = append(pts, point(s.At, float64(s.RSSBytes), scale, now))
	}
	return strings.Join(pts, " ")
}

// playersPoints draws the players of history while their count was known,
// over the largest count or maximum.
func playersPoints(history []nodeapi.Sample, now time.Time) string {
	scale := 1.0
	for _, s := range history {
		if s.Players.Known {
			scale = max(scale, float64(s.Players.Online), float64(s.Players.Max))
		}
	}
	var pts []string
	for _, s := range history {
		if s.Players.Known {
			pts = append(pts, point(s.At, float64(s.Players.Online), scale, now))
		}
	}
	return strings.Join(pts, " ")
}

// point places value, taken at at, in the sparkline box: now on the right,
// an hour ago on the left, scale at the top.
func point(at time.Time, value, scale float64, now time.Time) string {
	age := min(now.Sub(at), sparkSpan)
	x := min(sparkWidth, sparkWidth*(1-float64(age)/float64(sparkSpan))) // a clock ahead stays on the right
	y := sparkMargin + (1-value/scale)*sparkInner
	return fmt.Sprintf("%.1f,%.1f", x, y)
}

func formatBytes(b int64) string {
	const mib, gib = 1 << 20, 1 << 30
	switch {
	case b >= gib:
		return fmt.Sprintf("%.1f GiB", float64(b)/gib)
	case b >= 10*mib:
		return fmt.Sprintf("%d MiB", b/mib)
	}
	return fmt.Sprintf("%.1f MiB", float64(b)/mib)
}

func formatPlayers(p nodeapi.Players) string {
	if !p.Known {
		return "unknown"
	}
	return fmt.Sprintf("%d / %d", p.Online, p.Max)
}

func formatUptime(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d d %d h", int(d.Hours())/24, int(d.Hours())%24)
}
