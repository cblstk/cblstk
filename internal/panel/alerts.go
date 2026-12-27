package panel

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// botExpires is how long a Telegram bot waits, since the last look, for its chat
// to be found.
const botExpires = time.Hour

// Errors of where alerts go.
var (
	// ErrNoAlertTarget means that alerts don't go there, or no longer.
	ErrNoAlertTarget = errors.New("alerts don't go there any more")
	// ErrAlertName means that a target can't have that name.
	ErrAlertName = fmt.Errorf("the name must have 1 to %d characters", maxDisplayName)
	// ErrUndelivered means that a test did not arrive.
	ErrUndelivered = errors.New("the alert did not arrive")
	// ErrTelegram means that Telegram did not answer, or not as expected.
	ErrTelegram = errors.New("can't ask Telegram")
	// ErrBotForgotten means that the panel waits for no chat with that code.
	ErrBotForgotten = errors.New("that took too long: paste the bot's token again")
)

// AlertTarget is a place that alerts go to, as an admin sees it. What it
// takes to send something there never leaves the panel.
type AlertTarget struct {
	ID    int64
	Name  string
	Kind  alert.Kind
	Place string // the host, or the Telegram bot's name
	Last  Delivery
}

// Delivery is how sending something to a target went. The zero Delivery means
// that nothing was sent since cblstk started.
type Delivery struct {
	At      time.Time // when it arrived, or was given up
	Problem string    // why it did not arrive, "" if it did
}

// AlertBot is a Telegram bot that waits for someone to send it Code from the
// chat that alerts shall go to.
type AlertBot struct {
	Bot  alert.Bot
	Code string
}

// alerts sends alerts, and knows what was reported already. It keeps that in
// memory only: a restart may repeat an alert.
type alerts struct {
	client *alert.Client
	log    *slog.Logger
	bots   pending[AlertBot] // by code

	mu     sync.Mutex
	broken map[trouble]bool
	places map[placeID]*place
}

// trouble is something that goes wrong with a server, by the event that says
// so.
type trouble struct {
	server int64
	event  alert.Event
}

// placeID is a row in alert_targets, or in push_browsers.
type placeID struct {
	browser bool
	id      int64
}

// place is what alerts knows of where something is sent.
type place struct {
	last Delivery
	busy <-chan struct{} // closes when what was sent there last is through; nil if nothing was
}

func newAlerts(client *alert.Client, log *slog.Logger) *alerts {
	return &alerts{client: client, log: log, broken: map[trouble]bool{}, places: map[placeID]*place{}}
}

// turns records if t is broken, and reports whether that is news.
func (a *alerts) turns(t trouble, broken bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.broken[t] == broken {
		return false
	}
	a.broken[t] = broken
	return true
}

// place returns the place id. The caller holds the lock.
func (a *alerts) place(id placeID) *place {
	if a.places[id] == nil {
		a.places[id] = &place{}
	}
	return a.places[id]
}

// queue gives the caller its turn at place id: it waits until before closes,
// unless that is nil, sends, and calls done.
func (a *alerts) queue(id placeID) (before <-chan struct{}, done func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	mine := make(chan struct{})
	p := a.place(id)
	before, p.busy = p.busy, mine
	return before, func() { close(mine) }
}

// delivered records how sending something to place id went, at at.
func (a *alerts) delivered(id placeID, err error, at time.Time) {
	d := Delivery{At: at}
	if err != nil {
		d.Problem = err.Error()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.place(id).last = d
}

func (a *alerts) last(id placeID) Delivery {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.place(id).last
}

// reportState reports a crash, and that a server runs again after one.
func (s *Service) reportState(ctx context.Context, ev nodeapi.StateEvent) {
	switch ev.To {
	case nodeapi.StateCrashed:
		s.report(ctx, ev.ServerID, true, alert.Message{Event: alert.Crashed, ExitCode: ev.ExitCode, At: ev.At})
	case nodeapi.StateRunning:
		s.report(ctx, ev.ServerID, false, alert.Message{Event: alert.Crashed, At: ev.At})
	}
}

// reportBackup reports that server id's scheduled backups fail, or work again,
// if last was one.
func (s *Service) reportBackup(ctx context.Context, id int64, last nodeapi.LastTask) {
	if last.Task == nodeapi.TaskBackup && last.Backup.Kind() == nodeapi.BackupAuto {
		s.report(ctx, id, last.Failed, alert.Message{Event: alert.BackupFailed, At: last.At})
	}
}

// report tells every recipient that what m, a failure of server id, is about is
// broken, or that it works again. It does so only when that has changed: a
// failure that repeats is one alert. It doesn't wait for
// them.
func (s *Service) report(ctx context.Context, id int64, broken bool, m alert.Message) {
	if !s.alerts.turns(trouble{server: id, event: m.Event}, broken) {
		return
	}
	if !broken {
		m.Event = m.Event.Over()
	}
	srv, err := s.Store.Server(ctx, id)
	if err != nil {
		s.log.Error("send an alert", "event", m.Event, "err", err)
		return
	}
	m.Server = srv.Name
	list, err := s.recipients(ctx)
	if err != nil { // there may be some all the same
		s.log.Error("send an alert", "event", m.Event, "server", srv.Name, "err", err)
	}
	for _, r := range list {
		before, done := s.alerts.queue(r.id)
		s.tasks.Go(func() {
			defer done()
			if before != nil {
				<-before
			}
			s.deliver(s.watching, r, m)
		})
	}
}

// recipient is a target or a browser that alerts go to.
type recipient struct {
	id    placeID
	name  string
	place string // what may be shown of where it is
	to    alert.Receiver
}

// recipients returns all that alerts go to now. With an error, it returns those
// that it could read.
func (s *Service) recipients(ctx context.Context) ([]recipient, error) {
	targets, targetsErr := s.alertTargets(ctx)
	browsers, browsersErr := s.pushBrowsers(ctx)
	return append(targets, browsers...), errors.Join(targetsErr, browsersErr)
}

// deliver sends m to r, however long that takes, unless ctx ends.
func (s *Service) deliver(ctx context.Context, r recipient, m alert.Message) {
	err := s.alerts.client.Send(ctx, r.to, m)
	if ctx.Err() != nil {
		return // the panel shuts down
	}
	s.delivered(ctx, r, err)
	if err != nil {
		s.log.Warn("an alert did not arrive", "event", m.Event, "server", m.Server, "target", r.name, "at", r.place, "err", err)
	}
}

// delivered records how sending something to r went. A browser that is gone is
// forgotten.
func (s *Service) delivered(ctx context.Context, r recipient, err error) {
	s.alerts.delivered(r.id, err, s.now())
	if !errors.Is(err, alert.ErrGone) {
		return
	}
	if err := exec(ctx, s.db, `DELETE FROM push_browsers WHERE id = ?`, r.id.id); err != nil {
		s.log.Error("forget a browser that is gone", "target", r.name, "err", err)
	}
}

// eachTarget calls do with every target and where it is, in the order they were
// added.
func (s *Service) eachTarget(ctx context.Context, do func(AlertTarget, alert.Target)) error {
	return eachRow(ctx, s.db, `SELECT id, name, kind, address, secret, chat FROM alert_targets ORDER BY id`, func(rows *sql.Rows) error {
		var (
			shown AlertTarget
			t     alert.Target
		)
		if err := rows.Scan(&shown.ID, &shown.Name, &t.Kind, &t.Address, &t.Secret, &t.Chat); err != nil {
			return err
		}
		shown.Kind, shown.Place, shown.Last = t.Kind, t.String(), s.alerts.last(placeID{id: shown.ID})
		do(shown, t)
		return nil
	})
}

// alertTargets returns the targets as recipients.
func (s *Service) alertTargets(ctx context.Context) ([]recipient, error) {
	var list []recipient
	err := s.eachTarget(ctx, func(shown AlertTarget, t alert.Target) {
		list = append(list, recipient{id: placeID{id: shown.ID}, name: shown.Name, place: shown.Place, to: t})
	})
	if err != nil {
		return nil, fmt.Errorf("alert targets: %w", err)
	}
	return list, nil
}

// AlertTargets lists where alerts go, in the order it was added. Admins only.
func (s *Service) AlertTargets(ctx context.Context, by Actor) ([]AlertTarget, error) {
	if !by.Admin {
		return nil, fmt.Errorf("alert targets: %w", ErrForbidden)
	}
	var list []AlertTarget
	if err := s.eachTarget(ctx, func(shown AlertTarget, _ alert.Target) { list = append(list, shown) }); err != nil {
		return nil, fmt.Errorf("alert targets: %w", err)
	}
	return list, nil
}

// AddAlertTarget has every alert go to t too, which the page calls name.
// Admins only: cblstk calls whatever address t has.
func (s *Service) AddAlertTarget(ctx context.Context, by Actor, name string, t alert.Target) error {
	if !by.Admin {
		return fmt.Errorf("add an alert target: %w", ErrForbidden)
	}
	name, ok := displayName(name)
	if !ok {
		return fmt.Errorf("add an alert target: %w", ErrAlertName)
	}
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := exec(ctx, tx, `INSERT INTO alert_targets (name, kind, address, secret, chat) VALUES (?, ?, ?, ?, ?)`,
			name, t.Kind, t.Address, t.Secret, t.Chat); err != nil {
			return err
		}
		return audit(ctx, tx, by, "alert_target_add", fmt.Sprintf("%s, %s %s", name, t.Kind, t))
	})
	if err != nil {
		return fmt.Errorf("add an alert target: %w", err)
	}
	return nil
}

// RemoveAlertTarget has no more alerts go to target id. Admins only.
func (s *Service) RemoveAlertTarget(ctx context.Context, by Actor, id int64) error {
	return s.removePlace(ctx, by, `DELETE FROM alert_targets WHERE id = ? RETURNING name`, id, "alert_target_remove")
}

// TestAlertTarget sends a test to target id, once, and waits for it: if it
// does not arrive, the error is an ErrUndelivered that says why. Admins only.
func (s *Service) TestAlertTarget(ctx context.Context, by Actor, id int64) error {
	return s.testAlert(ctx, by, placeID{id: id})
}

func (s *Service) testAlert(ctx context.Context, by Actor, id placeID) error {
	if !by.Admin {
		return fmt.Errorf("test alerts: %w", ErrForbidden)
	}
	list, err := s.recipients(ctx)
	i := slices.IndexFunc(list, func(r recipient) bool { return r.id == id })
	if i < 0 {
		return fmt.Errorf("test alerts: %w", cmp.Or(err, ErrNoAlertTarget))
	}
	err = s.alerts.client.Try(ctx, list[i].to, alert.Message{Event: alert.Test, At: s.now()})
	s.delivered(ctx, list[i], err)
	if err != nil {
		return fmt.Errorf("test alerts: %w", because(ErrUndelivered, err))
	}
	return nil
}

// FindAlertBot asks Telegram for the bot with token, and returns it with a
// code for AddAlertChat. Admins only.
func (s *Service) FindAlertBot(ctx context.Context, by Actor, token string) (AlertBot, error) {
	if !by.Admin {
		return AlertBot{}, fmt.Errorf("find a Telegram bot: %w", ErrForbidden)
	}
	bot, err := s.alerts.client.Bot(ctx, token)
	if err != nil {
		return AlertBot{}, fmt.Errorf("find a Telegram bot: %w", telegramError(err))
	}
	found := AlertBot{Bot: bot, Code: rand.Text()}
	s.keepBot(found)
	return found, nil
}

func (s *Service) keepBot(b AlertBot) {
	now := s.now()
	s.alerts.bots.put(b.Code, b, now, now.Add(botExpires))
}

// AddAlertChat has every alert go to the Telegram chat that sent code to the
// bot that FindAlertBot returned it with. As long as that can be tried again,
// it returns the bot with the error. Admins only.
func (s *Service) AddAlertChat(ctx context.Context, by Actor, code string) (AlertBot, error) {
	if !by.Admin {
		return AlertBot{}, fmt.Errorf("add a Telegram chat: %w", ErrForbidden)
	}
	b, ok := s.alerts.bots.take(code, s.now())
	if !ok {
		return AlertBot{}, fmt.Errorf("add a Telegram chat: %w", ErrBotForgotten)
	}
	target, name, err := s.alerts.client.FindChat(ctx, b.Bot, b.Code)
	if err != nil {
		s.keepBot(b)
		return b, fmt.Errorf("add a Telegram chat: %w", telegramError(err))
	}
	if _, ok := displayName(name); !ok {
		name = target.String()
	}
	return AlertBot{}, s.AddAlertTarget(ctx, by, name, target)
}

// telegramError is err, from asking Telegram, as an ErrTelegram unless whoever
// asked can do something about it.
func telegramError(err error) error {
	if errors.Is(err, alert.ErrToken) || errors.Is(err, alert.ErrNoChat) {
		return err
	}
	return because(ErrTelegram, err)
}

// because says why something is kind. Refusal then shows both.
func because(kind, cause error) error {
	return fmt.Errorf("%w: %w", kind, cause)
}
