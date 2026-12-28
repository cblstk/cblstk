package offsite

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"

	"filippo.io/age"
)

// workFactor is what it costs to make a key of a passphrase, for a copy and for
// whoever tries passphrases: 2^18 rounds of scrypt and 256 MiB of memory for a
// moment. It is the age program's own, and nothing that costs more is opened:
// the storage could ask for far more.
const workFactor = 18

// Errors of a Storage that a caller can tell apart.
var (
	ErrPassphrase = errors.New("the copy was made with another passphrase")
	ErrNotFound   = errors.New("there is no such copy")
)

var (
	errSize  = errors.New("the backup is not as long as it was")
	errOther = errors.New("the storage doesn't give back what was sent to it")
)

// Client opens storage. The zero value works.
type Client struct {
	Transport http.RoundTripper // nil: http.DefaultTransport
	// Dial connects to an SSH server; nil: as package net does.
	Dial       func(ctx context.Context, network, address string) (net.Conn, error)
	WorkFactor int   // of new copies, for tests; 0: 18, the most that is opened
	PartSize   int64 // bytes that a file is sent in at a time, at least, for tests; 0: 16 MiB
}

func (c Client) dialer() dialer {
	if c.Dial != nil {
		return c.Dial
	}
	return new(net.Dialer).DialContext
}

// Storage keeps files at a Target, encrypted: nothing gets there that can be
// read without the passphrase but the files' names and sizes. A name is one that
// fs.ValidPath allows, with folders before the last slash.
//
// Its errors can be shown to an admin and logged: they never hold a secret.
type Storage struct {
	at         store
	workFactor int
}

// File is a file at a Target.
type File struct {
	Name string
	Size int64 // bytes, encrypted
}

// store is one kind of storage. It neither encrypts nor knows what it stores.
type store interface {
	// put stores the size bytes that r has as name, in place of what is there.
	// If r fails, or ends too early, there is no new file.
	put(ctx context.Context, name string, r io.Reader, size int64) error
	// get returns the file name, or ErrNotFound.
	get(ctx context.Context, name string) (io.ReadCloser, error)
	// list returns the files whose names begin with prefix.
	list(ctx context.Context, prefix string) ([]File, error)
	// delete deletes the file name. That there is none is no error.
	delete(ctx context.Context, name string) error
	// clean deletes what puts that were cut short have left there, of files
	// whose names begin with prefix.
	clean(ctx context.Context, prefix string) error
}

// Open returns the storage at t. It asks nothing of it yet.
func (c Client) Open(t Target) (*Storage, error) {
	s, part := &Storage{workFactor: cmp.Or(c.WorkFactor, workFactor)}, cmp.Or(c.PartSize, partSize)
	switch t.Kind {
	case S3:
		s.at = newS3(t, c.Transport, part)
	case SFTP:
		at, err := newSFTP(t, c.dialer(), part)
		if err != nil {
			return nil, err
		}
		s.at = at
	case WebDAV:
		s.at = newWebDAV(t, c.Transport, part)
	default:
		return nil, fmt.Errorf("unknown kind of storage %q", t.Kind)
	}
	return s, nil
}

// Put stores r, which has size bytes, encrypted with passphrase as name. A file
// of that name is replaced. If r turns out to have fewer or more bytes, or Put
// fails otherwise, nothing is stored.
func (s *Storage) Put(ctx context.Context, name string, r io.Reader, size int64, passphrase string) error {
	recipient, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return err
	}
	recipient.SetWorkFactor(s.workFactor)
	encrypted, err := age.EncryptReader(&exactly{r: r, left: size}, recipient)
	if err != nil {
		return err
	}
	return s.at.put(ctx, name, encrypted, encryptedSize(size, s.workFactor))
}

// encryptedSize is how many bytes age makes of size bytes: a header, which only
// the work factor makes longer or shorter, a nonce, and 16 bytes for each 64 KiB
// or what is left of them. Even an empty file has one of those.
func encryptedSize(size int64, workFactor int) int64 {
	const (
		header = len("age-encryption.org/v1\n") + len("-> scrypt ") + 22 + len(" \n") + 43 + len("\n--- ") + 43 + len("\n")
		nonce  = 16
		chunk  = 64 << 10
		tag    = 16
	)
	chunks := max(1, (size+chunk-1)/chunk)
	return int64(header+len(strconv.Itoa(workFactor))+nonce) + size + chunks*tag
}

// exactly reads r and fails if it has more or fewer than left bytes. It passes
// none of those on that are too many: age, which looks one byte ahead, overlooks
// an error that comes with that byte.
type exactly struct {
	r    io.Reader
	left int64
}

func (e *exactly) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	e.left -= int64(n)
	if e.left < 0 || errors.Is(err, io.EOF) && e.left > 0 {
		return 0, errSize
	}
	return n, err
}

// Get returns the content of the file name, decrypted with passphrase. The error
// is ErrNotFound or ErrPassphrase if it is one of these. A file that was damaged
// or cut short fails while it is read: what was read until then is as it was
// stored, and only at its end is it sure to be whole.
func (s *Storage) Get(ctx context.Context, name, passphrase string) (io.ReadCloser, error) {
	identity, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return nil, err
	}
	identity.SetMaxWorkFactor(workFactor)
	encrypted, err := s.at.get(ctx, name)
	if err != nil {
		return nil, err
	}
	content, err := age.Decrypt(encrypted, identity)
	if err != nil {
		_ = encrypted.Close()
		if errors.Is(err, age.ErrIncorrectIdentity) {
			return nil, ErrPassphrase
		}
		return nil, fmt.Errorf("not a copy that can be opened: %w", err)
	}
	return struct {
		io.Reader
		io.Closer
	}{content, encrypted}, nil
}

// List returns the files whose names begin with prefix. It leaves out names that
// nothing here can have given.
func (s *Storage) List(ctx context.Context, prefix string) ([]File, error) {
	all, err := s.at.list(ctx, prefix)
	if err != nil {
		return nil, err
	}
	var files []File
	for _, f := range all {
		if fs.ValidPath(f.Name) && strings.HasPrefix(f.Name, prefix) {
			files = append(files, f)
		}
	}
	return files, nil
}

// Delete deletes the file name. That there is none is no error.
func (s *Storage) Delete(ctx context.Context, name string) error { return s.at.delete(ctx, name) }

// Clean deletes what is left of Puts that were cut short, of files whose names
// begin with prefix. Nothing may be putting one there meanwhile.
func (s *Storage) Clean(ctx context.Context, prefix string) error { return s.at.clean(ctx, prefix) }

// Check tries all that copies need, with a small file called name that it
// deletes again.
func (s *Storage) Check(ctx context.Context, name, passphrase string) error {
	content := []byte("A test by cblstk: " + rand.Text())
	if err := s.Put(ctx, name, bytes.NewReader(content), int64(len(content)), passphrase); err != nil {
		return fmt.Errorf("store a test file: %w", err)
	}
	err := s.readsBack(ctx, name, passphrase, content)
	last, cancel := lastWords(ctx)
	defer cancel()
	if gone := s.Delete(last, name); err == nil && gone != nil {
		return fmt.Errorf("delete the test file: %w", gone)
	}
	return err
}

// readsBack checks that the file name has content, and that a list has it.
func (s *Storage) readsBack(ctx context.Context, name, passphrase string, content []byte) error {
	f, err := s.Get(ctx, name, passphrase)
	if err != nil {
		return fmt.Errorf("read the test file: %w", err)
	}
	defer func() { _ = f.Close() }()
	got, err := io.ReadAll(io.LimitReader(f, int64(len(content))+1))
	if err != nil {
		return fmt.Errorf("read the test file: %w", err)
	}
	files, err := s.List(ctx, name)
	if err != nil {
		return fmt.Errorf("list the test file: %w", err)
	}
	if !bytes.Equal(got, content) || len(files) != 1 {
		return errOther
	}
	return nil
}
