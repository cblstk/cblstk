package panel

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
)

// The bounds of what an admin sets for off-site backups. The schema's CHECK
// repeats those of what to keep.
const (
	MinPassphrase = 12 // characters
	MaxPassphrase = 256
	MinCopyKeep   = 1
	MaxCopyKeep   = 1000
)

// installPrefix begins the folder of every cblstk at a storage, so that these
// can be listed without all else that is there.
const installPrefix = "cblstk-"

// Errors of off-site backups. A copy that isn't there is offsite.ErrNotFound.
var (
	// ErrNoOffsite means that backups are copied nowhere.
	ErrNoOffsite = errors.New("no storage is set up for off-site backups")
	// ErrPassphraseRules means that copies can't be encrypted with that.
	ErrPassphraseRules = fmt.Errorf("the passphrase must have %d to %d characters", MinPassphrase, MaxPassphrase)
	// ErrCopyKeep means a number of copies out of its bounds.
	ErrCopyKeep = fmt.Errorf("the number of copies to keep must be from %d to %d", MinCopyKeep, MaxCopyKeep)
	// ErrStorage means that the storage refuses, or doesn't answer.
	ErrStorage = errors.New("the off-site storage can't be used")
)

// OffsiteTarget is where backups are copied to, as an admin sees it. The secret
// and the passphrase never leave the panel.
type OffsiteTarget struct {
	Kind        offsite.Kind
	Address     string
	Region      string
	Folder      string // S3's bucket
	Username    string // S3's access key
	Fingerprint string // of the key that an SFTP machine must have
	Keep        int    // how many scheduled copies of each server
	Total       int64  // bytes of all copies of the servers here
	Last        Delivery
}

// offsiteSetup is a target with all that copies need, as it is stored.
type offsiteSetup struct {
	target     offsite.Target
	passphrase string
	install    string // the folder there that the copies are in
	keep       int
}

// valid reports what an admin can't have chosen.
func (o offsiteSetup) valid() error {
	n := utf8.RuneCountInString(o.passphrase)
	switch {
	case n < MinPassphrase || n > MaxPassphrase || !utf8.ValidString(o.passphrase):
		return ErrPassphraseRules
	case o.keep < MinCopyKeep || o.keep > MaxCopyKeep:
		return ErrCopyKeep
	}
	return nil
}

// samePlace reports whether o's copies are where other's are. Another user can
// have a home folder of their own at the same address, but S3's access key only
// opens the bucket.
func (o offsiteSetup) samePlace(other offsiteSetup) bool {
	a, b := o.target, other.target
	return o.install == other.install && a.Kind == b.Kind && a.Address == b.Address && a.Folder == b.Folder &&
		(a.Kind == offsite.S3 || a.Username == b.Username)
}

// offsiteState is what a Service knows of off-site backups besides what is
// stored.
type offsiteState struct {
	client   offsite.Client
	machines pending[offsite.Target] // that wait to be confirmed, by code
	setting  sync.Mutex              // held while an admin changes the storage
	opening  sync.Mutex              // held while a copy is opened, which takes a lot of memory
	changed  chan struct{}           // holds a value once the storage was changed

	restoring   context.Context // ends when no copy may be read any more
	endRestores context.CancelFunc

	mu   sync.Mutex
	stop context.CancelFunc // ends the copy on its way
	last Delivery           // how the last copy went
	key  string             // that cblstk made last to log in with, "" if none was needed yet
}

func newOffsiteState(ctx context.Context) *offsiteState {
	o := &offsiteState{changed: make(chan struct{}, 1), stop: func() {}}
	o.restoring, o.endRestores = context.WithCancel(ctx)
	return o
}

// begin returns the context of a look at what to copy, which ends if the
// storage is changed meanwhile.
func (o *offsiteState) begin(ctx context.Context) (context.Context, context.CancelFunc) {
	o.mu.Lock()
	defer o.mu.Unlock()
	ctx, o.stop = context.WithCancel(ctx)
	return ctx, o.stop
}

// restart has copying start over, with the storage that is stored now.
func (o *offsiteState) restart() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.last = Delivery{}
	select {
	case o.changed <- struct{}{}:
	default: // it has yet to see the last change, and will see this one
	}
	o.stop()
}

// copied records how a copy went, at at.
func (o *offsiteState) copied(err error, at time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.last = Delivery{At: at}
	if err != nil {
		o.last.Problem = err.Error()
	}
}

func (o *offsiteState) lastCopy() Delivery {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.last
}

// readOffsite returns where backups are copied to, or ErrNoOffsite.
func readOffsite(ctx context.Context, db interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}) (offsiteSetup, error) {
	var o offsiteSetup
	t := &o.target
	err := db.QueryRowContext(ctx, `SELECT kind, address, region, folder, username, secret, host_key, passphrase, install, keep FROM offsite_target`).
		Scan(&t.Kind, &t.Address, &t.Region, &t.Folder, &t.Username, &t.Secret, &t.HostKey, &o.passphrase, &o.install, &o.keep)
	if errors.Is(err, sql.ErrNoRows) {
		return offsiteSetup{}, ErrNoOffsite
	}
	return o, err
}

// Offsite returns where backups are copied to, how much is there, and how the
// last copy went. It doesn't ask the storage. The error is ErrNoOffsite if they
// aren't. Admins only.
func (s *Service) Offsite(ctx context.Context, by Actor) (OffsiteTarget, error) {
	if !by.Admin {
		return OffsiteTarget{}, fmt.Errorf("off-site backups: %w", ErrForbidden)
	}
	o, err := readOffsite(ctx, s.db)
	if err != nil {
		return OffsiteTarget{}, fmt.Errorf("off-site backups: %w", err)
	}
	t := OffsiteTarget{
		Kind: o.target.Kind, Address: o.target.Address, Region: o.target.Region, Folder: o.target.Folder, Username: o.target.Username,
		Keep: o.keep, Last: s.offsite.lastCopy(),
	}
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(sum(size), 0) FROM offsite_copies WHERE NOT deleted`).Scan(&t.Total); err != nil {
		return OffsiteTarget{}, fmt.Errorf("size of the off-site copies: %w", err)
	}
	if t.Kind == offsite.SFTP {
		if t.Fingerprint, err = offsite.Fingerprint(o.target.HostKey); err != nil {
			return OffsiteTarget{}, fmt.Errorf("off-site backups: the machine's key: %w", err)
		}
	}
	return t, nil
}

// SetOffsite has every backup copied to t, encrypted with passphrase, and keeps
// the last keep scheduled copies of each server. An empty passphrase is the one
// that is stored. It first tries t with a small file: if that doesn't work, the
// error is an ErrStorage that says why, and nothing changes. At another storage
// than before copying starts anew, but for the copies of this cblstk that are
// there already. Admins only: cblstk calls whatever address t has.
func (s *Service) SetOffsite(ctx context.Context, by Actor, t offsite.Target, passphrase string, keep int) error {
	err := s.changeOffsite(ctx, by, func(old offsiteSetup, err error) (offsiteSetup, error) {
		if errors.Is(err, ErrNoOffsite) {
			old, err = offsiteSetup{install: installPrefix + strings.ToLower(rand.Text())}, nil
		}
		return offsiteSetup{target: t, passphrase: cmp.Or(passphrase, old.passphrase), install: old.install, keep: keep}, err
	}, s.tryOut)
	if err != nil {
		return fmt.Errorf("set up off-site backups: %w", err)
	}
	s.offsite.restart()
	return nil
}

// ChangeOffsite changes the passphrase, for new copies, and how many scheduled
// ones to keep. An empty passphrase is the one that is stored. Admins only.
func (s *Service) ChangeOffsite(ctx context.Context, by Actor, passphrase string, keep int) error {
	err := s.changeOffsite(ctx, by, func(o offsiteSetup, err error) (offsiteSetup, error) {
		o.passphrase, o.keep = cmp.Or(passphrase, o.passphrase), keep
		return o, err
	}, nil)
	if err != nil {
		return fmt.Errorf("change off-site backups: %w", err)
	}
	return nil
}

// changeOffsite stores what change makes of what readOffsite returns. If tryOut
// isn't nil, it is asked first for the copies that are there.
func (s *Service) changeOffsite(ctx context.Context, by Actor, change func(offsiteSetup, error) (offsiteSetup, error), tryOut func(context.Context, offsiteSetup) ([]Copy, error)) error {
	if !by.Admin {
		return ErrForbidden
	}
	s.offsite.setting.Lock()
	defer s.offsite.setting.Unlock()
	old, err := readOffsite(ctx, s.db)
	next, err := change(old, err)
	if err != nil {
		return err
	}
	if err := next.valid(); err != nil {
		return err
	}
	var there []Copy
	if tryOut != nil {
		if there, err = tryOut(ctx, next); err != nil {
			return because(ErrStorage, err)
		}
	}
	return inTx(ctx, s.db, func(tx *sql.Tx) error {
		t := next.target
		if err := exec(ctx, tx, `INSERT OR REPLACE INTO offsite_target (id, kind, address, region, folder, username, secret, host_key, passphrase, install, keep)
			VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, t.Kind, t.Address, t.Region, t.Folder, t.Username, t.Secret, t.HostKey, next.passphrase, next.install, next.keep); err != nil {
			return err
		}
		if !next.samePlace(old) {
			if err := s.startAnew(ctx, tx, there); err != nil {
				return err
			}
		}
		return audit(ctx, tx, by, "offsite_set", fmt.Sprintf("%s %s, keep %d", t.Kind, t, next.keep))
	})
}

// startAnew forgets what was copied, but for there.
func (s *Service) startAnew(ctx context.Context, tx *sql.Tx, there []Copy) error {
	if err := exec(ctx, tx, `DELETE FROM offsite_copies`); err != nil {
		return err
	}
	for _, c := range there {
		if err := storeCopy(ctx, tx, c, s.now()); err != nil {
			return err
		}
	}
	return nil
}

// tryOut checks that o's storage does all that copies need, and returns the
// copies that o has there.
func (s *Service) tryOut(ctx context.Context, o offsiteSetup) ([]Copy, error) {
	storage, err := s.offsite.client.Open(o.target)
	if err != nil {
		return nil, err
	}
	var there []Copy
	err = inAMinute(ctx, func(ctx context.Context) error {
		if err := storage.Check(ctx, o.install+"/test", o.passphrase); err != nil {
			return err
		}
		there, err = listCopies(ctx, storage, o.install+"/")
		return err
	})
	return there, err
}

// inAMinute calls ask, for someone who waits for it, and gives up after a
// minute.
func inAMinute(ctx context.Context, ask func(context.Context) error) error {
	limited, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	err := ask(limited)
	if err != nil && limited.Err() != nil && ctx.Err() == nil {
		return errors.New("no answer in a minute")
	}
	return err
}

// RemoveOffsite has backups copied nowhere. The copies stay where they are.
// Admins only.
func (s *Service) RemoveOffsite(ctx context.Context, by Actor) error {
	if !by.Admin {
		return fmt.Errorf("remove off-site backups: %w", ErrForbidden)
	}
	s.offsite.setting.Lock()
	defer s.offsite.setting.Unlock()
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		old, err := readOffsite(ctx, tx)
		if err != nil {
			return err
		}
		if err := exec(ctx, tx, `DELETE FROM offsite_target; DELETE FROM offsite_copies`); err != nil {
			return err
		}
		return audit(ctx, tx, by, "offsite_remove", fmt.Sprintf("%s %s", old.target.Kind, old.target))
	})
	if err != nil {
		return fmt.Errorf("remove off-site backups: %w", err)
	}
	s.offsite.restart()
	return nil
}

// SwitchCopying turns copying server id's backups on or off. What was copied
// stays. by needs owner or better.
func (s *Service) SwitchCopying(ctx context.Context, by Actor, id int64, on bool) error {
	if _, err := s.allowed(ctx, by, id, RoleOwner); err != nil {
		return err
	}
	detail := "off"
	if on {
		detail = "on"
	}
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := exec(ctx, tx, `UPDATE servers SET offsite = ? WHERE id = ?`, on, id); err != nil {
			return err
		}
		return auditOn(ctx, tx, by, id, "server_offsite", detail)
	})
	if err != nil {
		return fmt.Errorf("turn copying of server %d %s: %w", id, detail, err)
	}
	return nil
}
