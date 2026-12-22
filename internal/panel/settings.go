package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The bounds of ServerSettings, which the schema's CHECKs repeat.
const (
	MaxSleepAfterMin = 1440 // a day
	MaxBackupEveryH  = 168  // a week
	MinBackupKeep    = 1
	MaxBackupKeep    = 100
)

// ErrInvalidSettings means a server's settings are out of their bounds.
var ErrInvalidSettings = errors.New("invalid settings")

// ProblemsError lists everything wrong with what a user typed, in the order
// of the form, so that they can fix it all at once.
type ProblemsError struct {
	What     error // ErrInvalidSettings or ErrInvalidServer
	Problems []string
}

func (e *ProblemsError) Error() string {
	return e.What.Error() + ": " + strings.Join(e.Problems, "; ")
}

func (e *ProblemsError) Unwrap() error { return e.What }

// setting is one of a server's settings, with its bounds and the problem
// a value out of them is.
type setting struct {
	value    *int
	min, max int
	problem  string
}

// settings are st's settings, in the order of the settings form.
func (st *ServerSettings) settings() []setting {
	return []setting{
		{&st.SleepAfterMin, 0, MaxSleepAfterMin, fmt.Sprintf("Sleep after must be a whole number of minutes, from 0 (never) to %d.", MaxSleepAfterMin)},
		{&st.BackupEveryH, 0, MaxBackupEveryH, fmt.Sprintf("Back up every must be a whole number of hours, from 0 (never) to %d.", MaxBackupEveryH)},
		{&st.BackupKeep, MinBackupKeep, MaxBackupKeep, fmt.Sprintf("Keep must be a whole number of backups, from %d to %d.", MinBackupKeep, MaxBackupKeep)},
	}
}

// ParseSettings reads the settings form: minutes empty before a server
// sleeps, hours between scheduled backups, and how many of those to keep.
// It reports every problem at once, as a ProblemsError.
func ParseSettings(sleepAfterMin, backupEveryH, backupKeep string) (ServerSettings, error) {
	var st ServerSettings
	for i, raw := range []string{sleepAfterMin, backupEveryH, backupKeep} {
		v, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			v = -1 // not a whole number: below every bound
		}
		*st.settings()[i].value = v
	}
	if err := st.validate(); err != nil {
		return ServerSettings{}, err
	}
	return st, nil
}

// validate reports every setting out of its bounds, as a ProblemsError.
func (st ServerSettings) validate() error {
	var problems []string
	for _, s := range st.settings() {
		if *s.value < s.min || *s.value > s.max {
			problems = append(problems, s.problem)
		}
	}
	if len(problems) > 0 {
		return &ProblemsError{What: ErrInvalidSettings, Problems: problems}
	}
	return nil
}

func (st ServerSettings) String() string {
	return fmt.Sprintf("sleep after %d min, back up every %d h, keep %d", st.SleepAfterMin, st.BackupEveryH, st.BackupKeep)
}

// SetSettings stores server id's sleep and backup settings, audited, and
// hands the node the server's new spec. If the node cannot take it, the
// server gets its settings with its next start. by needs owner or better.
func (s *Service) SetSettings(ctx context.Context, by Actor, id int64, st ServerSettings) error {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return err
	}
	if err := st.validate(); err != nil {
		return fmt.Errorf("settings of server %d: %w", id, err)
	}
	err = inTx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE servers SET sleep_after_min = ?, backup_every_h = ?, backup_keep = ? WHERE id = ?`,
			st.SleepAfterMin, st.BackupEveryH, st.BackupKeep, id); err != nil {
			return err
		}
		return auditOn(ctx, tx, by, id, "server_settings", st.String())
	})
	if err != nil {
		return fmt.Errorf("settings of server %d: %w", id, err)
	}
	srv.Settings = st
	if err := s.node.UpdateServer(ctx, srv.spec()); err != nil {
		s.log.Warn("hand the node a server's settings; it gets them with its next start", "server_id", id, "err", err)
	}
	return nil
}
