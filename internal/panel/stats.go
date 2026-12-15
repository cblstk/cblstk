package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// ServerStats is what the panel shows of a server's use.
type ServerStats struct {
	Running    bool          // the server has a process: Node is set
	Node       nodeapi.Stats // the node's latest sample and the last hour
	MonthHours float64       // hours run this calendar month (UTC), a run going on included
}

// Stats returns server id's stats, for a viewer or better. A server without
// a process has only its hours.
func (s *Service) Stats(ctx context.Context, by Actor, id int64) (ServerStats, error) {
	if _, err := s.Server(ctx, by, id); err != nil {
		return ServerStats{}, err
	}
	now := s.now()
	hours, err := s.monthHours(ctx, id, now)
	if err != nil {
		return ServerStats{}, fmt.Errorf("stats of server %d: %w", id, err)
	}
	st := ServerStats{MonthHours: hours}
	node, err := s.node.Stats(ctx, id)
	switch {
	case errors.Is(err, nodeapi.ErrNotRunning), errors.Is(err, nodeapi.ErrUnknownServer):
		return st, nil
	case err != nil:
		return ServerStats{}, fmt.Errorf("stats of server %d: %w", id, err)
	}
	st.Running, st.Node = true, node
	return st, nil
}

// run is one usage row: a run of a server, its stop zero while it goes on.
type run struct {
	start, stop time.Time
}

// monthHours reads server id's runs of this month and adds up their hours.
func (s *Service) monthHours(ctx context.Context, id int64, now time.Time) (float64, error) {
	from := monthStart(now)
	rows, err := s.db.QueryContext(ctx, `SELECT started_at, stopped_at FROM usage
		WHERE server_id = ? AND (stopped_at IS NULL OR julianday(stopped_at) > julianday(?))`,
		id, from.Format(timeFormat))
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	var runs []run
	for rows.Next() {
		var start string
		var stop sql.NullString
		if err := rows.Scan(&start, &stop); err != nil {
			return 0, err
		}
		r, err := parseRun(start, stop)
		if err != nil {
			return 0, err
		}
		runs = append(runs, r)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return hoursIn(runs, from, now), nil
}

func parseRun(start string, stop sql.NullString) (run, error) {
	var r run
	var err error
	if r.start, err = time.Parse(time.RFC3339, start); err != nil {
		return run{}, fmt.Errorf("usage: %w", err)
	}
	if stop.Valid {
		if r.stop, err = time.Parse(time.RFC3339, stop.String); err != nil {
			return run{}, fmt.Errorf("usage: %w", err)
		}
	}
	return r, nil
}

// monthStart is the start of now's calendar month, in UTC.
func monthStart(now time.Time) time.Time {
	y, m, _ := now.UTC().Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
}

// hoursIn adds up the hours of runs between from and now. A run going on
// counts up to now.
func hoursIn(runs []run, from, now time.Time) float64 {
	var total time.Duration
	for _, r := range runs {
		stop := r.stop
		if stop.IsZero() {
			stop = now
		}
		start := r.start
		if start.Before(from) {
			start = from
		}
		if stop.After(start) {
			total += stop.Sub(start)
		}
	}
	return total.Hours()
}
