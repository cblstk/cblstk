package panel

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/release"
)

// fakeReleases answers each question with the next of its answers, and the
// last one from then on.
type fakeReleases struct {
	answers []releaseAnswer
	asked   atomic.Int64 // how often it was asked
}

type releaseAnswer struct {
	latest string // "": a failure
	takes  time.Duration
}

func (f *fakeReleases) Latest(ctx context.Context) (release.Version, error) {
	a := f.answers[min(int(f.asked.Add(1)), len(f.answers))-1]
	select {
	case <-ctx.Done():
		return release.Version{}, ctx.Err()
	case <-time.After(a.takes):
	}
	if a.latest == "" {
		return release.Version{}, errors.New("GitHub is down")
	}
	return release.Parse(a.latest)
}

func version(t testing.TB, s string) release.Version {
	t.Helper()
	v, err := release.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// watching is a service that runs v0.7.3 and watches source, and what it
// logs. It must be called in a synctest bubble.
func watching(t *testing.T, source ReleaseSource, system bool) (*Service, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	check := ReleaseCheck{Source: source, Running: version(t, "v0.7.3"), SystemInstall: system}
	s := &Service{releases: releaseWatch{ReleaseCheck: check, log: slog.New(slog.NewTextHandler(&logs, nil))}}
	go s.WatchReleases(t.Context())
	synctest.Wait()
	return s, &logs
}

// after lets d pass in the bubble, and what was due by then finish.
func after(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func TestNewRelease(t *testing.T) {
	tests := []struct {
		name   string
		latest string
		want   bool
	}{
		{name: "newer", latest: "v0.7.4", want: true},
		{name: "newer by number, not by letter", latest: "v0.10.0", want: true},
		{name: "the same", latest: "v0.7.3"},
		{name: "older", latest: "v0.7.2"},
		{name: "unknown", latest: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, _ := watching(t, &fakeReleases{answers: []releaseAnswer{{latest: tt.latest}}}, false)
				got, ok := s.NewRelease(CLI)
				if ok != tt.want {
					t.Fatalf("NewRelease = %v, %v; want one: %v", got, ok, tt.want)
				}
				if ok && (got.Latest != version(t, tt.latest) || got.Running != version(t, "v0.7.3")) {
					t.Errorf("NewRelease = %v, want %s over v0.7.3", got, tt.latest)
				}
			})
		})
	}
}

func TestNewReleaseIsForAdmins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := watching(t, &fakeReleases{answers: []releaseAnswer{{latest: "v0.7.4"}}}, true)
		if _, ok := s.NewRelease(Actor{UserID: 1, Admin: true}); !ok {
			t.Error("an admin sees no new release")
		}
		if got, ok := s.NewRelease(Actor{UserID: 2}); ok || got != (NewRelease{}) {
			t.Errorf("a user who is no admin sees %v", got)
		}
	})
}

// update.sh is for system installs only.
func TestNewReleaseHasCommandsOnASystemInstall(t *testing.T) {
	for _, system := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			s, _ := watching(t, &fakeReleases{answers: []releaseAnswer{{latest: "v0.7.4"}}}, system)
			got, _ := s.NewRelease(CLI)
			if has := strings.HasSuffix(got.Commands, "sudo sh update.sh v0.7.4"); has != system || !system && got.Commands != "" {
				t.Errorf("on a system install (%v) the commands are %q", system, got.Commands)
			}
		})
	}
}

func TestWatchReleasesAsksDaily(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := &fakeReleases{answers: []releaseAnswer{{latest: "v0.7.3"}, {latest: "v0.7.4"}, {latest: "v0.7.3"}}}
		s, logs := watching(t, source, false)
		after(24*time.Hour - time.Second)
		if _, ok := s.NewRelease(CLI); ok || source.asked.Load() != 1 {
			t.Errorf("within a day: asked %d times, a new release: %v", source.asked.Load(), ok)
		}
		after(time.Second)
		if _, ok := s.NewRelease(CLI); !ok || source.asked.Load() != 2 {
			t.Errorf("after a day: asked %d times, a new release: %v", source.asked.Load(), ok)
		}
		// GitHub no longer has it: it was taken back.
		after(24 * time.Hour)
		if _, ok := s.NewRelease(CLI); ok || source.asked.Load() != 3 {
			t.Errorf("after two days: asked %d times, a new release: %v", source.asked.Load(), ok)
		}
		if logs.Len() != 0 {
			t.Errorf("logs: %s", logs)
		}
	})
}

func TestWatchReleasesTriesAgainInAnHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := &fakeReleases{answers: []releaseAnswer{{latest: "v0.7.4"}, {}, {latest: "v0.7.5"}}}
		s, logs := watching(t, source, false)
		after(24 * time.Hour)
		if got, ok := s.NewRelease(CLI); !ok || got.Latest != version(t, "v0.7.4") {
			t.Errorf("after a failure: %v, %v; want what was known", got, ok)
		}
		if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "GitHub is down") {
			t.Errorf("logs: %q, want why it failed", logs)
		}
		after(time.Hour - time.Second)
		if source.asked.Load() != 2 {
			t.Errorf("asked %d times within an hour of a failure, want 2", source.asked.Load())
		}
		after(time.Second)
		if got, _ := s.NewRelease(CLI); source.asked.Load() != 3 || got.Latest != version(t, "v0.7.5") {
			t.Errorf("an hour after a failure: asked %d times, %v", source.asked.Load(), got)
		}
	})
}

// No page waits for GitHub.
func TestNewReleaseDoesNotWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := watching(t, &fakeReleases{answers: []releaseAnswer{{latest: "v0.7.4", takes: time.Minute}}}, false)
		start := time.Now()
		if _, ok := s.NewRelease(CLI); ok || time.Since(start) != 0 {
			t.Errorf("NewRelease = %v after %s, while GitHub is asked", ok, time.Since(start))
		}
		after(time.Minute)
		if _, ok := s.NewRelease(CLI); !ok {
			t.Error("no new release once GitHub has answered")
		}
	})
}

func TestWatchReleasesEnds(t *testing.T) {
	for name, takes := range map[string]time.Duration{"waiting": 0, "asking": time.Minute} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var logs bytes.Buffer
				source := &fakeReleases{answers: []releaseAnswer{{latest: "v0.7.4", takes: takes}}}
				s := &Service{releases: releaseWatch{
					ReleaseCheck: ReleaseCheck{Source: source, Running: version(t, "v0.7.3")}, log: slog.New(slog.NewTextHandler(&logs, nil)),
				}}
				ctx, cancel := context.WithCancel(t.Context())
				ended := false
				go func() { s.WatchReleases(ctx); ended = true }()
				synctest.Wait()
				cancel()
				synctest.Wait()
				if !ended || logs.Len() != 0 {
					t.Errorf("ended: %v, logs: %q; want it over, with nothing to say", ended, &logs)
				}
			})
		})
	}
}

func TestWatchReleasesOff(t *testing.T) {
	var s Service
	s.WatchReleases(t.Context()) // returns at once
	if got, ok := s.NewRelease(CLI); ok {
		t.Errorf("NewRelease = %v without a source", got)
	}
}
