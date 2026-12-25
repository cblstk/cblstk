package panel

import (
	"context"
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
	log *slog.Logger

	mu     sync.Mutex
	latest release.Version // zero until the source has answered
}

// WatchReleases asks for the latest release at once, then every day, until
// ctx ends. After a failure, which is only logged, it asks again in an hour
// and keeps what it knew.
func (s *Service) WatchReleases(ctx context.Context) {
	if s.releases.Source == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.releases.ask(ctx)):
		}
	}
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

// NewRelease returns the release that by can update to. ok is false when
// there is none, or none is known, and for whoever is not an admin. It
// never waits for the source.
func (s *Service) NewRelease(by Actor) (_ NewRelease, ok bool) {
	if !by.Admin {
		return NewRelease{}, false
	}
	return s.releases.newer()
}

// newer is the latest release if it is newer than the one that runs.
func (w *releaseWatch) newer() (_ NewRelease, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.latest.Compare(w.Running) <= 0 {
		return NewRelease{}, false
	}
	r := NewRelease{Latest: w.latest, Running: w.Running}
	if w.SystemInstall {
		r.Commands = w.latest.UpdateCommands()
	}
	return r, true
}
