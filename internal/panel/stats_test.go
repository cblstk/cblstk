package panel

import (
	"errors"
	"math"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

func TestHoursIn(t *testing.T) {
	month := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	now := month.Add(10 * 24 * time.Hour)
	at := func(h float64) time.Time { return month.Add(time.Duration(h * float64(time.Hour))) }
	tests := []struct {
		name string
		runs []run
		want float64
	}{
		{name: "none", want: 0},
		{name: "one closed run", runs: []run{{start: at(1), stop: at(3)}}, want: 2},
		{name: "a run from last month counts from the 1st", runs: []run{{start: at(-5), stop: at(2)}}, want: 2},
		{name: "a run going on counts to now", runs: []run{{start: at(239)}}, want: 1},
		{name: "a run of last month", runs: []run{{start: at(-5), stop: at(-1)}}, want: 0},
		{name: "several", runs: []run{{start: at(-1), stop: at(1)}, {start: at(5), stop: at(5.5)}, {start: at(238)}}, want: 3.5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hoursIn(tt.runs, month, now); math.Abs(got-tt.want) > 1e-9 {
				t.Errorf("hoursIn = %g, want %g", got, tt.want)
			}
		})
	}
}

func TestMonthStart(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 30, 0, 0, time.FixedZone("CET", 3600))
	if got, want := monthStart(now), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("monthStart = %s, want %s: months are UTC", got, want)
	}
	if got, want := monthStart(time.Date(2026, 12, 1, 0, 30, 0, 0, time.FixedZone("CET", 3600))), time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("monthStart of 00:30 CET on the 1st = %s, want %s", got, want)
	}
}

func TestStats(t *testing.T) {
	f := newFixture(t, seedDemo,
		`INSERT INTO usage VALUES (1, '2026-11-30T23:00:00.000Z', '2026-12-01T02:00:00.000Z', 2048),
			(1, '2026-12-10T10:00:00.000Z', '2026-12-10T10:30:00.000Z', 2048)`)
	// After New, whose reconcile closes the open row of a server the node
	// doesn't run.
	if _, err := f.db.ExecContext(t.Context(), `INSERT INTO usage VALUES (1, '2026-12-15T09:00:00.000Z', NULL, 2048)`); err != nil {
		t.Fatal(err)
	}
	f.svc.now = func() time.Time { return time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC) }
	ctx := t.Context()
	node := nodeapi.Stats{Sample: nodeapi.Sample{RSSBytes: 42, Players: nodeapi.Players{Online: 1, Max: 20, Known: true}}}
	f.node.mu.Lock()
	f.node.stats = node
	f.node.mu.Unlock()

	st, err := f.svc.Stats(ctx, CLI, 1)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if !st.Running || st.Node.RSSBytes != 42 || st.Node.Players != node.Players {
		t.Errorf("Stats = %+v, want the node's", st)
	}
	if math.Abs(st.MonthHours-3.5) > 1e-9 {
		t.Errorf("MonthHours = %g, want 2 + 0.5 + 1", st.MonthHours)
	}

	// Without a process there is nothing from the node, but the hours.
	for _, err := range []error{nodeapi.ErrNotRunning, nodeapi.ErrUnknownServer} {
		f.node.mu.Lock()
		f.node.statsErr = err
		f.node.mu.Unlock()
		st, err := f.svc.Stats(ctx, CLI, 1)
		if err != nil || st.Running || math.Abs(st.MonthHours-3.5) > 1e-9 {
			t.Errorf("Stats of a server without a process = %+v, %v; want not running, 3.5 hours", st, err)
		}
	}

	broken := errors.New("cgroup gone")
	f.node.mu.Lock()
	f.node.statsErr = broken
	f.node.mu.Unlock()
	if _, err := f.svc.Stats(ctx, CLI, 1); !errors.Is(err, broken) {
		t.Errorf("Stats = %v, want the node's error", err)
	}
}
