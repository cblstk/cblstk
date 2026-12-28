package panel

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
)

// machineExpires is how long the panel waits for an admin to confirm a machine,
// who may first have to let cblstk's key log in there.
const machineExpires = time.Hour

// ErrMachineForgotten means that the panel waits for no answer about a machine
// with that code.
var ErrMachineForgotten = errors.New("that took too long: find the machine again")

// OffsiteMachine is a machine with SFTP that an admin has yet to confirm. The
// password never leaves the panel.
type OffsiteMachine struct {
	Code        string // for ConfirmOffsiteMachine
	Place       string // the folder and the address
	Fingerprint string // of the machine's key, as ssh shows it
	KeyLine     string // lets cblstk's key log in, for authorized_keys there; "" with a password
}

// FindOffsiteMachine asks the machine at t, of offsite.ParseSFTP, for its key,
// without logging in there. Backups are copied to it once an admin has confirmed
// it with ConfirmOffsiteMachine. Without a password in t cblstk's own key logs
// in. If the machine doesn't answer, the error is an ErrStorage. Admins only.
func (s *Service) FindOffsiteMachine(ctx context.Context, by Actor, t offsite.Target) (OffsiteMachine, error) {
	if !by.Admin {
		return OffsiteMachine{}, fmt.Errorf("find a machine: %w", ErrForbidden)
	}
	if t.Secret == "" {
		key, err := s.offsiteKey(ctx)
		if err != nil {
			return OffsiteMachine{}, fmt.Errorf("find a machine: %w", err)
		}
		t.Secret = key
	}
	if err := inAMinute(ctx, func(ctx context.Context) (err error) {
		t.HostKey, err = s.offsite.client.HostKey(ctx, t)
		return err
	}); err != nil {
		return OffsiteMachine{}, fmt.Errorf("find a machine: %w", because(ErrStorage, err))
	}
	code, now := rand.Text(), s.now()
	s.offsite.machines.put(code, t, now, now.Add(machineExpires))
	return machineOf(code, t)
}

// offsiteKey returns the key that cblstk logs in with: the one that is stored,
// or else the last one it made, so that its line needs to be added only once.
func (s *Service) offsiteKey(ctx context.Context) (string, error) {
	o, err := readOffsite(ctx, s.db)
	if err != nil && !errors.Is(err, ErrNoOffsite) {
		return "", err
	}
	if o.target.Kind == offsite.SFTP && offsite.IsKey(o.target.Secret) {
		return o.target.Secret, nil
	}
	s.offsite.mu.Lock()
	defer s.offsite.mu.Unlock()
	if s.offsite.key == "" {
		s.offsite.key, err = offsite.NewKey()
		return s.offsite.key, err
	}
	return s.offsite.key, nil
}

// machineOf is t, which waits with code, as an admin sees it.
func machineOf(code string, t offsite.Target) (OffsiteMachine, error) {
	m := OffsiteMachine{Code: code, Place: t.String()}
	var err error
	if m.Fingerprint, err = offsite.Fingerprint(t.HostKey); err != nil {
		return OffsiteMachine{}, err
	}
	if offsite.IsKey(t.Secret) {
		m.KeyLine, err = offsite.PublicLine(t.Secret)
	}
	return m, err
}

// OffsiteMachine returns the machine that FindOffsiteMachine found with code, or
// ErrMachineForgotten. Admins only.
func (s *Service) OffsiteMachine(by Actor, code string) (OffsiteMachine, error) {
	t, err := s.foundMachine(by, code)
	if err != nil {
		return OffsiteMachine{}, err
	}
	return machineOf(code, t)
}

func (s *Service) foundMachine(by Actor, code string) (offsite.Target, error) {
	if !by.Admin {
		return offsite.Target{}, fmt.Errorf("a machine that was found: %w", ErrForbidden)
	}
	t, ok := s.offsite.machines.get(code, s.now())
	if !ok {
		return offsite.Target{}, fmt.Errorf("a machine that was found: %w", ErrMachineForgotten)
	}
	return t, nil
}

// ConfirmOffsiteMachine is SetOffsite for the machine that FindOffsiteMachine
// found with code: it is the one that by means. If that fails, it can be tried
// again. Admins only.
func (s *Service) ConfirmOffsiteMachine(ctx context.Context, by Actor, code, passphrase string, keep int) error {
	t, err := s.foundMachine(by, code)
	if err != nil {
		return err
	}
	if err := s.SetOffsite(ctx, by, t, passphrase, keep); err != nil {
		return err
	}
	s.offsite.machines.take(code, s.now())
	return nil
}
