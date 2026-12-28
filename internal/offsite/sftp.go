package offsite

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"os"
	"path"
	"strings"
	"sync/atomic"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const (
	readAhead = 4 << 20  // bytes; a file is read in many requests at once
	maxListed = 32 << 20 // bytes that say what is in all folders of a list, enough for some 100 000 files
)

// ErrHostKey means that a machine isn't the one that an admin confirmed.
var ErrHostKey = errors.New("the other machine's key is not the one that was confirmed")

// sshSFTP is a folder on a machine with an SSH server. Each method connects
// anew: nothing is shared, and nothing is left open between two copies.
type sshSFTP struct {
	target  Target
	hostKey ssh.PublicKey
	login   []ssh.AuthMethod
	dial    dialer
	part    int64 // the size of a part
}

type dialer func(ctx context.Context, network, address string) (net.Conn, error)

func newSFTP(t Target, dial dialer, part int64) (*sshSFTP, error) {
	hostKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(t.HostKey))
	if err != nil {
		return nil, errors.New("nobody has confirmed the other machine's key")
	}
	return &sshSFTP{target: t, hostKey: hostKey, login: login(t.Secret), dial: dial, part: part}, nil
}

// login is how secret, a key of NewKey or a password, logs in. Some servers ask
// for a password in a dialog of their own.
func login(secret string) []ssh.AuthMethod {
	if key, err := ssh.ParsePrivateKey([]byte(secret)); err == nil {
		return []ssh.AuthMethod{ssh.PublicKeys(key)}
	}
	return []ssh.AuthMethod{ssh.Password(secret), ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
		answers := make([]string, len(questions))
		for i := range questions {
			if !echos[i] {
				answers[i] = secret
			}
		}
		return answers, nil
	})}
}

// NewKey returns a new key to log in with, as the Secret of a Target.
func NewKey() (string, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	block, err := ssh.MarshalPrivateKey(key, "cblstk")
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(block)), nil
}

// PublicLine returns the line that lets the key secret log in, for the file
// authorized_keys on the other machine.
func PublicLine(secret string) (string, error) {
	key, err := ssh.ParsePrivateKey([]byte(secret))
	if err != nil {
		return "", errors.New("not a key")
	}
	return line(key.PublicKey()) + " cblstk", nil
}

func line(key ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

// Fingerprint returns the fingerprint of hostKey, as ssh and ssh-keygen show it.
func Fingerprint(hostKey string) (string, error) {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(hostKey))
	if err != nil {
		return "", errors.New("not a key")
	}
	return ssh.FingerprintSHA256(key), nil
}

// HostKey asks the machine at t, which is SFTP, for its key, as t's HostKey is to
// be once an admin has confirmed it. It doesn't log in.
func (c Client) HostKey(ctx context.Context, t Target) (string, error) {
	limited, w := watch(ctx, idle)
	defer w.stop()
	conn, err := c.dialer()(limited, "tcp", t.Address)
	if err != nil {
		return "", w.why(err)
	}
	defer context.AfterFunc(limited, func() { _ = conn.Close() })()
	defer func() { _ = conn.Close() }()
	var key ssh.PublicKey
	_, _, _, err = ssh.NewClientConn(conn, t.Address, &ssh.ClientConfig{
		User: t.Username, HostKeyAlgorithms: hostKeyAlgorithms(nil),
		HostKeyCallback: func(_ string, _ net.Addr, shown ssh.PublicKey) error {
			key = shown
			return errors.New("that is all")
		},
	})
	if key == nil {
		return "", w.why(err)
	}
	return line(key), nil
}

// hostKeyAlgorithms is what a machine is asked to show itself with: the kind of
// key that is known, if there is one, or else what ssh prefers. The others are
// there so that a machine with other keys is known for that.
func hostKeyAlgorithms(known ssh.PublicKey) []string {
	rsa := []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	all := append([]string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521}, rsa...)
	switch {
	case known == nil:
		return all
	case known.Type() == ssh.KeyAlgoRSA:
		return append(rsa, all...)
	}
	return append([]string{known.Type()}, all...)
}

// passes is whether the same may work later: not if the other machine has
// answered, but if the connection broke.
func passes(err error) bool {
	_, isFinal := errors.AsType[final](err)
	_, isAnswer := errors.AsType[*sftp.StatusError](err)
	return !isFinal && !isAnswer && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission)
}

// connection is a login on the other machine.
type connection struct {
	files *sftp.Client
	conn  net.Conn
	left  atomic.Int64 // bytes that may still come
	watcher
}

// metered is what the other machine sends on c.
type metered struct {
	io.Reader
	c *connection
}

func (m metered) Read(p []byte) (int, error) {
	n, err := m.Reader.Read(p)
	if m.c.left.Add(-int64(n)) < 0 {
		m.c.cancel(errTooMany)
	}
	return n, err
}

func (c *connection) close() {
	_ = c.conn.Close()
	c.stop()
}

// why is as a watcher's. The error of a connection that is lost also says io.EOF,
// which must not pass for the end of a file.
func (c *connection) why(err error) error {
	if errors.Is(err, sftp.ErrSSHFxConnectionLost) {
		err = sftp.ErrSSHFxConnectionLost
	}
	return c.watcher.why(err)
}

// connect logs in and checks that the folder is there. It isn't made: it may be
// on a disk that isn't mounted.
func (s *sshSFTP) connect(ctx context.Context) (*connection, error) {
	limited, w := watch(ctx, idle)
	conn, err := s.dial(limited, "tcp", s.target.Address)
	if err != nil {
		defer w.stop()
		return nil, w.why(err)
	}
	context.AfterFunc(limited, func() { _ = conn.Close() })
	c := &connection{conn: conn, watcher: w}
	c.left.Store(math.MaxInt64)
	if err := s.begin(c); err != nil {
		defer c.close()
		return nil, c.why(err)
	}
	return c, nil
}

func (s *sshSFTP) begin(c *connection) error {
	client, err := s.logIn(c.conn)
	if err != nil {
		return err
	}
	if c.files, err = openFiles(client, c); err != nil {
		return fmt.Errorf("the other machine has no SFTP: %w", err)
	}
	folder, err := c.files.Stat(s.target.Folder)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !folder.IsDir() {
		return final{fmt.Errorf("the other machine has no folder %s", s.target.Folder)}
	}
	return err
}

func (s *sshSFTP) logIn(conn net.Conn) (*ssh.Client, error) {
	known := false
	c, channels, requests, err := ssh.NewClientConn(conn, s.target.Address, &ssh.ClientConfig{
		User: s.target.Username, Auth: s.login, HostKeyAlgorithms: hostKeyAlgorithms(s.hostKey),
		HostKeyCallback: func(_ string, _ net.Addr, shown ssh.PublicKey) error {
			if line(shown) != line(s.hostKey) {
				return final{fmt.Errorf("%w: now it is %s", ErrHostKey, ssh.FingerprintSHA256(shown))}
			}
			known = true
			return nil
		},
	})
	switch {
	case err != nil && known:
		return nil, final{fmt.Errorf("the other machine refuses the user or password, or doesn't know the key: %w", err)}
	case err != nil:
		return nil, err
	}
	return ssh.NewClient(c, channels, requests), nil
}

// openFiles begins SFTP on c. Only what moves in it counts as moving: a server can
// keep the connection alive while its disk hangs.
func openFiles(client *ssh.Client, c *connection) (*sftp.Client, error) {
	session, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	in, err := session.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := session.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := session.RequestSubsystem("sftp"); err != nil {
		return nil, err
	}
	return sftp.NewClientPipe(metered{watched{out, c.watcher}, c}, watchedWriter{in, c.watcher}, sftp.UseConcurrentWrites(true))
}

// watchedWriter is watched, for what is written.
type watchedWriter struct {
	io.WriteCloser
	w watcher
}

func (b watchedWriter) Write(p []byte) (int, error) {
	n, err := b.WriteCloser.Write(p)
	b.w.moved()
	return n, err
}

// link connects when it is needed, and anew when the connection broke.
type link struct {
	s *sshSFTP
	c *connection // nil: there is none
}

// do calls work with a connection. If that breaks it calls work again, so work
// must be able to begin again after any part of it.
func (l *link) do(ctx context.Context, work func(c *connection) error) error {
	return again(ctx, func() (err error) {
		if l.c == nil {
			if l.c, err = l.s.connect(ctx); err != nil {
				return err
			}
		}
		if err = work(l.c); err == nil || !passes(err) {
			return err
		}
		err = l.c.why(err)
		l.close()
		return err
	}, passes)
}

func (l *link) close() {
	if l.c != nil {
		l.c.close()
		l.c = nil
	}
}

// once is do with a connection for work alone.
func (s *sshSFTP) once(ctx context.Context, work func(c *connection) error) error {
	l := link{s: s}
	defer l.close()
	return l.do(ctx, work)
}

func (s *sshSFTP) path(name string) string { return path.Join(s.target.Folder, name) }

func (s *sshSFTP) put(ctx context.Context, name string, r io.Reader, size int64) error {
	err := s.putParts(ctx, name, r, size)
	if err != nil {
		last, cancel := lastWords(ctx)
		defer cancel()
		_ = s.delete(last, name+unfinished) // clean does it otherwise
	}
	return err
}

func (s *sshSFTP) putParts(ctx context.Context, name string, r io.Reader, size int64) error {
	l := link{s: s}
	defer l.close()
	temporary := s.path(name + unfinished)
	part := make([]byte, min(size, s.part))
	for at := int64(0); at < size; at += int64(len(part)) {
		part = part[:min(size-at, int64(len(part)))]
		if _, err := io.ReadFull(r, part); err != nil {
			return err
		}
		if err := l.do(ctx, func(c *connection) error { return writePart(c.files, temporary, part, at) }); err != nil {
			return err
		}
	}
	return l.do(ctx, func(c *connection) error { return replace(c.files, temporary, s.path(name)) })
}

// writePart writes part at at in the file name, on the disk if the machine says
// so. The first one makes the file, and the folders that it is in.
func writePart(c *sftp.Client, name string, part []byte, at int64) error {
	flags := os.O_WRONLY
	if at == 0 {
		flags |= os.O_CREATE | os.O_TRUNC
		if err := c.MkdirAll(path.Dir(name)); err != nil {
			return fmt.Errorf("make its folder: %w", err)
		}
	}
	f, err := c.OpenFile(name, flags)
	if err != nil {
		return fmt.Errorf("write: %w", err)
	}
	_, err = f.WriteAt(part, at)
	if synced := f.Sync(); err == nil && !unsupported(synced) {
		err = synced
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	return notWritten(err)
}

// notWritten says that err, if there is one, came of writing. The protocol has no
// error of its own for a full disk.
func notWritten(err error) error {
	if err == nil {
		return nil
	}
	if e, ok := errors.AsType[*sftp.StatusError](err); ok && e.FxCode() == sftp.ErrSSHFxFailure {
		return fmt.Errorf("write (is its disk full?): %w", err)
	}
	return fmt.Errorf("write: %w", err)
}

func unsupported(err error) bool {
	e, ok := errors.AsType[*sftp.StatusError](err)
	return ok && e.FxCode() == sftp.ErrSSHFxOpUnsupported
}

// replace gives the file from the name to, whether there is one or not.
func replace(c *sftp.Client, from, to string) error {
	err := c.PosixRename(from, to)
	if unsupported(err) {
		if err := remove(c, to); err != nil {
			return err
		}
		err = c.Rename(from, to)
	}
	if err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	return nil
}

// remove removes the file name. That there is none is no error.
func remove(c *sftp.Client, name string) error {
	if err := c.Remove(name); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *sshSFTP) get(ctx context.Context, name string) (io.ReadCloser, error) {
	l := link{s: s}
	var file *sftp.File
	err := l.do(ctx, func(c *connection) (err error) {
		file, err = c.files.Open(s.path(name))
		return err
	})
	if err != nil {
		l.close()
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return download{bufio.NewReaderSize(file, readAhead), l.c}, nil
}

// download is a file that is read. Closing it ends its connection.
type download struct {
	r *bufio.Reader
	c *connection
}

func (d download) Read(p []byte) (int, error) {
	n, err := d.r.Read(p)
	if err != nil {
		err = d.c.why(err)
	}
	return n, err
}

func (d download) Close() error {
	d.c.close()
	return nil
}

func (s *sshSFTP) delete(ctx context.Context, name string) error {
	return s.once(ctx, func(c *connection) error { return remove(c.files, s.path(name)) })
}

func (s *sshSFTP) list(ctx context.Context, prefix string) ([]File, error) {
	var whole []File
	err := s.once(ctx, func(c *connection) error {
		all, err := s.walk(c, prefix)
		whole, _ = split(all)
		return err
	})
	return whole, err
}

func (s *sshSFTP) clean(ctx context.Context, prefix string) error {
	return s.once(ctx, func(c *connection) error {
		all, err := s.walk(c, prefix)
		if err != nil {
			return err
		}
		_, parts := split(all)
		for _, f := range parts {
			if err := remove(c.files, s.path(f.Name)); err != nil {
				return err
			}
		}
		return nil
	})
}

// walk is walk on c. The client keeps all of what is in a folder, however much
// that is, so the connection ends once that is too much for one walk.
func (s *sshSFTP) walk(c *connection, prefix string) ([]File, error) {
	c.left.Store(maxListed)
	defer c.left.Store(math.MaxInt64)
	return walk(prefix, func(folder string) ([]entry, error) {
		infos, err := c.files.ReadDir(s.path(folder))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		var entries []entry
		for _, i := range infos {
			if i.IsDir() || i.Mode().IsRegular() { // a link could lead anywhere
				entries = append(entries, entry{name: i.Name(), size: i.Size(), folder: i.IsDir()})
			}
		}
		return entries, err
	})
}
