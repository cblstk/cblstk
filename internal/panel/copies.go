package panel

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
)

// Copies is what there is of a server off-site. It is known without asking the
// storage.
type Copies struct {
	On      bool                 // a storage is set up; the zero Copies is what there is without one
	List    []Copy               // newest first
	Waiting []nodeapi.BackupName // the backups that are still to be copied
}

// Copies returns the off-site copies of server id's backups. by needs operator
// or better, as for the backups.
func (s *Service) Copies(ctx context.Context, by Actor, id int64) (Copies, error) {
	srv, err := s.allowed(ctx, by, id, RoleOperator)
	if err != nil {
		return Copies{}, err
	}
	o, err := readOffsite(ctx, s.db)
	if errors.Is(err, ErrNoOffsite) {
		return Copies{}, nil
	}
	if err != nil {
		return Copies{}, fmt.Errorf("copies of server %d: %w", id, err)
	}
	made, waiting, _, err := s.copyPlan(ctx, o, srv)
	if err != nil {
		return Copies{}, err
	}
	c := Copies{On: true}
	for _, m := range made {
		if !m.deleted {
			c.List = append(c.List, m.Copy)
		}
	}
	for _, b := range waiting {
		c.Waiting = append(c.Waiting, b.Name)
	}
	return c, nil
}

// copyOf returns the copy of server id's backup name, and where it is. The
// error is offsite.ErrNotFound if there is none.
func (s *Service) copyOf(ctx context.Context, id int64, name nodeapi.BackupName) (offsiteSetup, Copy, error) {
	o, err := readOffsite(ctx, s.db)
	if err != nil {
		return offsiteSetup{}, Copy{}, err
	}
	made, err := s.madeCopies(ctx, o, id)
	if err != nil {
		return offsiteSetup{}, Copy{}, err
	}
	i := slices.IndexFunc(made, func(c madeCopy) bool { return !c.deleted && c.Backup() == name })
	if i < 0 {
		return offsiteSetup{}, Copy{}, offsite.ErrNotFound
	}
	return o, made[i].Copy, nil
}

// RestoreCopy starts replacing server id's world with the off-site copy of its
// backup name, and returns once the node has begun to read it. The node refuses
// a server that is not stopped, and touches the world only when it has all of
// the copy. An empty passphrase is the one that is stored; the error is
// offsite.ErrPassphrase if the copy was made with another one. by needs owner or
// better.
func (s *Service) RestoreCopy(ctx context.Context, by Actor, id int64, name nodeapi.BackupName, passphrase string) error {
	if _, err := s.allowed(ctx, by, id, RoleOwner); err != nil {
		return err
	}
	o, c, err := s.copyOf(ctx, id, name)
	if err == nil {
		err = s.restoreCopy(ctx, by, id, o, c.CopyFile, passphrase)
	}
	if err != nil {
		return fmt.Errorf("restore server %d from the copy of %s: %w", id, name, err)
	}
	return nil
}

// restoreCopy is RestoreCopy of the copy file at o's storage.
func (s *Service) restoreCopy(ctx context.Context, by Actor, id int64, o offsiteSetup, file CopyFile, passphrase string) error {
	// It goes on once whoever asked has their answer.
	content, err := s.openCopy(s.offsite.restoring, o, file, cmp.Or(passphrase, o.passphrase))
	if err != nil {
		return s.storageProblem(by, err)
	}
	// That can take minutes, so by is asked for their role again, and the server
	// is as it is now. It can't be deleted before the node has begun, nor after.
	allowed := false
	err = s.alone(ctx, by, id, RoleOwner, func(srv Server) error {
		allowed = true
		return s.beginRestore(srv, content)
	})
	if !allowed {
		_ = content.Close()
	}
	if err != nil {
		return err
	}
	s.audit(ctx, by, id, "copy_restore", file.String())
	return nil
}

// beginRestore has the node replace srv's world with content, which it closes,
// and returns once the node reads it or has refused.
func (s *Service) beginRestore(srv Server, content io.ReadCloser) error {
	begun := make(chan struct{})
	ended := make(chan error, 1)
	s.tasks.Go(func() {
		defer func() { _ = content.Close() }()
		ended <- s.node.RestoreCopy(s.offsite.restoring, srv.spec(), &firstRead{r: content, first: sync.OnceFunc(func() { close(begun) })})
	})
	select {
	case <-begun:
		return nil
	case err := <-ended:
		select {
		case <-begun: // it was over quickly: the server's last task says how it went
			return nil
		default:
			return err
		}
	}
}

// firstRead reads r, and calls first before.
type firstRead struct {
	r     io.Reader
	first func()
}

func (f *firstRead) Read(p []byte) (int, error) {
	f.first()
	return f.r.Read(p)
}

// openCopy opens the copy file at o's storage. The passphrase's key takes a lot
// of memory, so only one is made at a time: ErrBusy otherwise.
func (s *Service) openCopy(ctx context.Context, o offsiteSetup, file CopyFile, passphrase string) (io.ReadCloser, error) {
	if !s.offsite.opening.TryLock() {
		return nil, nodeapi.ErrBusy
	}
	defer s.offsite.opening.Unlock()
	storage, err := s.offsite.client.Open(o.target)
	if err != nil {
		return nil, err
	}
	return storage.Get(ctx, file.String(), passphrase)
}

// storageProblem is err, from using the storage for by, as an ErrStorage unless
// by can do something about it. Only admins are told more: the log has it.
func (s *Service) storageProblem(by Actor, err error) error {
	for _, theirs := range []error{offsite.ErrNotFound, offsite.ErrPassphrase, nodeapi.ErrBusy} {
		if errors.Is(err, theirs) {
			return err
		}
	}
	if by.Admin {
		return because(ErrStorage, err)
	}
	s.log.Warn("use the off-site storage", "user_id", by.UserID, "err", err)
	return fmt.Errorf("%w: cblstk's log says why", ErrStorage)
}

// DeleteCopy deletes the off-site copy of server id's backup name. It isn't
// made again. by needs owner or better.
func (s *Service) DeleteCopy(ctx context.Context, by Actor, id int64, name nodeapi.BackupName) error {
	if _, err := s.allowed(ctx, by, id, RoleOwner); err != nil {
		return err
	}
	o, c, err := s.copyOf(ctx, id, name)
	if err == nil {
		err = s.deleteCopy(ctx, by, o, c)
	}
	if err != nil {
		return fmt.Errorf("delete the copy of %s of server %d: %w", name, id, err)
	}
	return nil
}

func (s *Service) deleteCopy(ctx context.Context, by Actor, o offsiteSetup, c Copy) error {
	if err := s.deleteFile(ctx, by, o, c.CopyFile); err != nil {
		return err
	}
	return s.ifStillAt(ctx, o, func(ctx context.Context, tx *sql.Tx) error {
		if err := exec(ctx, tx, `UPDATE offsite_copies SET deleted = 1 WHERE server_id = ? AND name = ?`, c.server, c.base.String()); err != nil {
			return err
		}
		return auditOn(ctx, tx, by, c.server, "copy_delete", c.Backup().String())
	})
}

// deleteFile deletes the copy file at o's storage, for by, who waits for it.
func (s *Service) deleteFile(ctx context.Context, by Actor, o offsiteSetup, file CopyFile) error {
	storage, err := s.offsite.client.Open(o.target)
	if err == nil {
		err = inAMinute(ctx, func(ctx context.Context) error { return storage.Delete(ctx, file.String()) })
	}
	if err != nil {
		return s.storageProblem(by, err)
	}
	return nil
}

// OlderCopies lists the copies at the storage that no server here has: those of
// servers that are gone, and of another cblstk, such as the one that ran on a
// machine that was lost. They are sorted by the server's name, each server's
// newest first. It asks the storage. Admins only.
func (s *Service) OlderCopies(ctx context.Context, by Actor) ([]Copy, error) {
	if !by.Admin {
		return nil, fmt.Errorf("older copies: %w", ErrForbidden)
	}
	list, err := s.olderCopies(ctx, by)
	if err != nil {
		return nil, fmt.Errorf("older copies: %w", err)
	}
	return list, nil
}

func (s *Service) olderCopies(ctx context.Context, by Actor) ([]Copy, error) {
	o, err := readOffsite(ctx, s.db)
	if err != nil {
		return nil, err
	}
	storage, err := s.offsite.client.Open(o.target)
	if err != nil {
		return nil, s.storageProblem(by, err)
	}
	var list []Copy
	if err := inAMinute(ctx, func(ctx context.Context) (err error) {
		list, err = listCopies(ctx, storage, installPrefix)
		return err
	}); err != nil {
		return nil, s.storageProblem(by, err)
	}
	servers, err := s.Store.Servers(ctx)
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(list, func(c Copy) bool { return c.ofAny(servers, o) })
	slices.SortFunc(list, func(a, b Copy) int {
		return cmp.Or(cmp.Compare(a.Server(), b.Server()), cmp.Compare(a.install, b.install), cmp.Compare(a.server, b.server), b.Backup().At().Compare(a.Backup().At()))
	})
	return list, nil
}

// ofAny reports whether f is a copy of one of servers, which this cblstk, whose
// copies are where o says, has.
func (f CopyFile) ofAny(servers []Server, o offsiteSetup) bool {
	return f.install == o.install && slices.ContainsFunc(servers, func(srv Server) bool { return srv.ID == f.server })
}

// RestoreOlder is RestoreCopy of the copy file, one of OlderCopies, into server
// id. Admins only.
func (s *Service) RestoreOlder(ctx context.Context, by Actor, id int64, file CopyFile, passphrase string) error {
	if !by.Admin {
		return fmt.Errorf("restore %s: %w", file, ErrForbidden)
	}
	if _, err := s.allowed(ctx, by, id, RoleOwner); err != nil {
		return err
	}
	o, err := readOffsite(ctx, s.db)
	if err == nil {
		err = s.restoreCopy(ctx, by, id, o, file, passphrase)
	}
	if err != nil {
		return fmt.Errorf("restore server %d from %s: %w", id, file, err)
	}
	return nil
}

// DeleteOlder deletes the copy file, one of OlderCopies. Admins only.
func (s *Service) DeleteOlder(ctx context.Context, by Actor, file CopyFile) error {
	if !by.Admin {
		return fmt.Errorf("delete %s: %w", file, ErrForbidden)
	}
	if err := s.deleteOlder(ctx, by, file); err != nil {
		return fmt.Errorf("delete %s: %w", file, err)
	}
	return nil
}

func (s *Service) deleteOlder(ctx context.Context, by Actor, file CopyFile) error {
	o, err := readOffsite(ctx, s.db)
	if err != nil {
		return err
	}
	servers, err := s.Store.Servers(ctx)
	if err != nil {
		return err
	}
	if file.ofAny(servers, o) { // DeleteCopy also records it
		return offsite.ErrNotFound
	}
	if err := s.deleteFile(ctx, by, o, file); err != nil {
		return err
	}
	return inTx(context.WithoutCancel(ctx), s.db, func(tx *sql.Tx) error {
		return audit(context.WithoutCancel(ctx), tx, by, "copy_delete", file.String())
	})
}
