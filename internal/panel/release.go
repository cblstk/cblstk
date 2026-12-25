package panel

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/release"
)

const (
	releaseEvery = 24 * time.Hour
	releaseRetry = time.Hour // after a failure
)

// ReleaseSource knows the latest release of cblstk. *release.Client is one.
type ReleaseSource interface {
	Latest(ctx context.Context) (release.Version, error)
}

// ReleaseCheck is how a Service finds out about new releases. The zero
// ReleaseCheck never asks.
type ReleaseCheck struct {
	Source        ReleaseSource // nil: never ask
	Running       release.Version
	SystemInstall bool // install.sh put cblstk here, so update.sh can update it
}

// NewRelease is a release newer than the cblstk that runs.
type NewRelease struct {
	Latest, Running release.Version
	Commands        string // what updates to it, "" where update.sh can't
}

// releaseWatch keeps the latest release, in memory only.
type releaseWatch struct {
	ReleaseCheck
	log    *slog.Logger
	turned chan struct{} // holds a value once the check was turned on or off

	mu     sync.Mutex
	on     bool            // as stored in settings
	latest release.Version // zero until the source has answered
}

func newReleaseWatch(check ReleaseCheck, on bool, log *slog.Logger) *releaseWatch {
	return &releaseWatch{ReleaseCheck: check, log: log, turned: make(chan struct{}, 1), on: on}
}

// WatchReleases asks for the latest release at once, then every day, until
// ctx ends. After a failure, which is only logged, it asks again in an hour
// and keeps what it knew. While the check is off it asks nothing; when it is
// turned on, it starts over.
func (s *Service) WatchReleases(ctx context.Context) {
	if s.releases.Source == nil {
		return
	}
	for {
		var again <-chan time.Time // never, while the check is off
		if s.releases.isOn() {
			again = time.After(s.releases.ask(ctx))
		}
		select {
		case <-ctx.Done():
			return
		case <-s.releases.turned:
		case <-again:
		}
	}
}

func (w *releaseWatch) isOn() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.on
}

// ask asks for the latest release and returns how long to wait until the
// next time.
func (w *releaseWatch) ask(ctx context.Context) time.Duration {
	latest, err := w.Source.Latest(ctx)
	if err != nil {
		if ctx.Err() == nil { // else shutdown cut it short
			w.log.Warn("look for a new cblstk", "err", err)
		}
		return releaseRetry
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.latest = latest
	return releaseEvery
}

// ChecksReleases reports whether the check for new releases is on. ok is
// false for whoever is not an admin, and for a build that never asks, on or
// not.
func (s *Service) ChecksReleases(by Actor) (on, ok bool) {
	if !by.Admin || s.releases.Source == nil {
		return false, false
	}
	return s.releases.isOn(), true
}

// SetReleaseCheck turns the check for new releases on or off, for good. Only
// admins may.
func (s *Service) SetReleaseCheck(ctx context.Context, by Actor, on bool) error {
	if !by.Admin {
		return fmt.Errorf("turn the check for releases on or off: %w", ErrForbidden)
	}
	detail := "off"
	if on {
		detail = "on"
	}
	err := s.releases.turn(on, func() error {
		return inTx(ctx, s.db, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `UPDATE settings SET release_check = ?`, on); err != nil {
				return err
			}
			return audit(ctx, tx, by, "release_check", detail)
		})
	})
	if err != nil {
		return fmt.Errorf("turn the check for releases %s: %w", detail, err)
	}
	return nil
}

// turn turns the check on or off, once store has stored it. It does nothing
// if the check is that way already.
func (w *releaseWatch) turn(on bool, store func() error) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.on == on {
		return nil
	}
	if err := store(); err != nil {
		return err
	}
	w.on = on
	select {
	case w.turned <- struct{}{}:
	default: // the watch has yet to see the last change, and will see this one
	}
	return nil
}

// NewRelease returns the release that by can update to. ok is false when
// there is none, none is known or the check is off, and for whoever is not an
// admin. It never waits for the source.
func (s *Service) NewRelease(by Actor) (_ NewRelease, ok bool) {
	if !by.Admin {
		return NewRelease{}, false
	}
	return s.releases.newer()
}

// newer is the latest release if it is newer than the one that runs and the
// check is on.
func (w *releaseWatch) newer() (_ NewRelease, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.on || w.latest.Compare(w.Running) <= 0 {
		return NewRelease{}, false
	}
	r := NewRelease{Latest: w.latest, Running: w.Running}
	if w.SystemInstall {
		r.Commands = w.latest.UpdateCommands()
	}
	return r, true
}
