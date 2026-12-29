package offsitetest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// home is where a login begins.
const home = "/home/backup"

// SFTP is a machine with an SSH server that only has SFTP. Its Dial needs no
// network.
type SFTP struct {
	User, Password string
	Dialog         bool       // it asks for the password in a dialog only, after the user's name
	Key            string     // the line of a key that may log in too, as authorized_keys has it
	Folder         string     // is there from the start, in the home folder
	HostKey        ssh.Signer // what the machine shows that it is itself with
	Endless        bool       // a list of any folder never ends
	// Before sees every request first, and answers in its place if it returns an
	// error.
	Before func(SFTPRequest) error

	mu     sync.Mutex
	files  map[string][]byte // by their whole path
	dirs   map[string]bool
	logins int
	tried  int
}

// SFTPRequest is what a client asks of an SFTP.
type SFTPRequest struct {
	Method string // as package sftp calls it, or WriteAt or ReadAt
	Path   string
	Offset int64
	// HangUp ends the connection, and Gone is closed once it has ended.
	HangUp func()
	Gone   <-chan struct{}
}

// NewSFTP returns a machine with an empty folder.
func NewSFTP() *SFTP {
	return &SFTP{
		User: "backup", Password: "s3cret pass", Folder: "backups", HostKey: NewHostKey(),
		files: map[string][]byte{}, dirs: map[string]bool{"/": true, "/home": true, home: true, home + "/backups": true},
	}
}

// NewHostKey returns a key for a machine.
func NewHostKey() ssh.Signer {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		panic(err)
	}
	return signer
}

const unfinished = ".part"

// Files returns the files in the folder that are whole.
func (s *SFTP) Files() map[string][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	files := map[string][]byte{}
	for name, content := range s.files {
		if in, ok := strings.CutPrefix(name, home+"/"+s.Folder+"/"); ok && !strings.HasSuffix(in, unfinished) {
			files[in] = bytes.Clone(content)
		}
	}
	return files
}

// Uploads returns the names of the files that were begun and aren't whole,
// sorted.
func (s *SFTP) Uploads() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for name := range s.files {
		if in, ok := strings.CutSuffix(name, unfinished); ok {
			names = append(names, strings.TrimPrefix(in, home+"/"+s.Folder+"/"))
		}
	}
	slices.Sort(names)
	return names
}

// Put puts a file in the folder.
func (s *SFTP) Put(name string, content []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	full := path.Join(home, s.Folder, name)
	s.files[full] = bytes.Clone(content)
	for dir := path.Dir(full); !s.dirs[dir]; dir = path.Dir(dir) {
		s.dirs[dir] = true
	}
}

// RemoveFolder removes the folder with all in it, as if its disk was taken out.
func (s *SFTP) RemoveFolder() {
	s.mu.Lock()
	defer s.mu.Unlock()
	within := func(name string) bool { return strings.HasPrefix(name+"/", path.Join(home, s.Folder)+"/") }
	maps.DeleteFunc(s.files, func(name string, _ []byte) bool { return within(name) })
	maps.DeleteFunc(s.dirs, func(name string, _ bool) bool { return within(name) })
}

// Logins returns how often someone tried to log in, and how often it worked.
func (s *SFTP) Logins() (tried, worked int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tried, s.logins
}

func (s *SFTP) count(n *int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	*n++
}

// Dial connects to the machine, whatever address it is called by.
func (s *SFTP) Dial(context.Context, string, string) (net.Conn, error) {
	there, here := pipe()
	go s.serve(here)
	return there, nil
}

func (s *SFTP) serve(conn *pipeEnd) {
	defer func() { _ = conn.Close() }()
	denied := errors.New("denied")
	config := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			s.count(&s.tried)
			if s.Dialog || s.Password == "" || c.User() != s.User || string(password) != s.Password {
				return nil, denied
			}
			return nil, nil
		},
		KeyboardInteractiveCallback: func(c ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := ask("", "", []string{"Name: ", "Password: "}, []bool{true, false})
			if err != nil || !s.Dialog || answers[0] != "" || c.User() != s.User || answers[1] != s.Password {
				return nil, denied
			}
			return nil, nil
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			s.count(&s.tried)
			allowed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(s.Key))
			if err != nil || c.User() != s.User || !bytes.Equal(key.Marshal(), allowed.Marshal()) {
				return nil, denied
			}
			return nil, nil
		},
	}
	config.AddHostKey(s.HostKey)
	_, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	s.count(&s.logins)
	go ssh.DiscardRequests(requests)
	for asked := range channels {
		channel, requests, err := asked.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range requests {
				_ = r.Reply(r.Type == "subsystem" && string(r.Payload[4:]) == "sftp", nil)
			}
		}()
		go func() {
			v := visit{s, conn}
			_ = sftp.NewRequestServer(channel, sftp.Handlers{FileGet: v, FilePut: v, FileCmd: v, FileList: v}, sftp.WithStartDirectory(home)).Serve()
			_ = channel.Close()
		}()
	}
}

// visit is one connection to the files of an SFTP.
type visit struct {
	*SFTP
	conn *pipeEnd
}

func (v visit) before(method, name string, offset int64) error {
	if v.Before == nil {
		return nil
	}
	return v.Before(SFTPRequest{Method: method, Path: strings.TrimPrefix(name, home+"/"), Offset: offset, HangUp: func() { _ = v.conn.Close() }, Gone: v.conn.gone})
}

func (v visit) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	if err := v.before(r.Method, r.Filepath, 0); err != nil {
		return nil, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.files[r.Filepath]; !ok {
		return nil, fs.ErrNotExist
	}
	return opened{v, r.Filepath}, nil
}

func (v visit) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	if err := v.before(r.Method, r.Filepath, 0); err != nil {
		return nil, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	_, exists := v.files[r.Filepath]
	flags := r.Pflags()
	if !v.dirs[path.Dir(r.Filepath)] || !exists && !flags.Creat {
		return nil, fs.ErrNotExist
	}
	if !exists || flags.Trunc {
		v.files[r.Filepath] = nil
	}
	return opened{v, r.Filepath}, nil
}

func (v visit) Filecmd(r *sftp.Request) error {
	if err := v.before(r.Method, r.Filepath, 0); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	content, isFile := v.files[r.Filepath]
	_, taken := v.files[r.Target]
	switch {
	case r.Method == "Mkdir" && !v.dirs[path.Dir(r.Filepath)]:
		return fs.ErrNotExist
	case r.Method == "Mkdir" && v.dirs[r.Filepath]:
		return sftp.ErrSSHFxFailure
	case r.Method == "Mkdir":
		v.dirs[r.Filepath] = true
	case r.Method == "Remove" && isFile:
		delete(v.files, r.Filepath)
	case r.Method == "Rename" && taken:
		return sftp.ErrSSHFxFailure
	case (r.Method == "Rename" || r.Method == "PosixRename") && isFile:
		delete(v.files, r.Filepath)
		v.files[r.Target] = content
	default:
		return fs.ErrNotExist
	}
	return nil
}

// PosixRename is a rename that replaces a file.
func (v visit) PosixRename(r *sftp.Request) error { return v.Filecmd(r) }

func (v visit) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if err := v.before(r.Method, r.Filepath, 0); err != nil {
		return nil, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	content, isFile := v.files[r.Filepath]
	switch {
	case r.Method == "List" && v.Endless:
		return endless{}, nil
	case r.Method == "List" && v.dirs[r.Filepath]:
		return v.entries(r.Filepath), nil
	case r.Method != "List" && isFile:
		return entries{entry{path.Base(r.Filepath), int64(len(content)), 0o600}}, nil
	case r.Method != "List" && v.dirs[r.Filepath]:
		return entries{entry{path.Base(r.Filepath), 0, fs.ModeDir | 0o700}}, nil
	}
	return nil, fs.ErrNotExist
}

// entries returns what is in dir, sorted.
func (v visit) entries(dir string) entries {
	var in entries
	for name, content := range v.files {
		if path.Dir(name) == dir {
			in = append(in, entry{path.Base(name), int64(len(content)), 0o600})
		}
	}
	for name := range v.dirs {
		if path.Dir(name) == dir && name != dir {
			in = append(in, entry{path.Base(name), 0, fs.ModeDir | 0o700})
		}
	}
	slices.SortFunc(in, func(a, b os.FileInfo) int { return strings.Compare(a.Name(), b.Name()) })
	return in
}

// opened is an open file.
type opened struct {
	visit
	name string
}

func (o opened) ReadAt(p []byte, off int64) (int, error) {
	if err := o.before("ReadAt", o.name, off); err != nil {
		return 0, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return bytes.NewReader(o.files[o.name]).ReadAt(p, off)
}

func (o opened) WriteAt(p []byte, off int64) (int, error) {
	if err := o.before("WriteAt", o.name, off); err != nil {
		return 0, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	content := o.files[o.name]
	if grow := int(off) + len(p) - len(content); grow > 0 {
		content = append(content, make([]byte, grow)...)
	}
	copy(content[off:], p)
	o.files[o.name] = content
	return len(p), nil
}

type entries []os.FileInfo

func (e entries) ListAt(p []os.FileInfo, off int64) (int, error) {
	if off >= int64(len(e)) {
		return 0, io.EOF
	}
	return copy(p, e[off:]), nil
}

type endless struct{}

func (endless) ListAt(p []os.FileInfo, off int64) (int, error) {
	for i := range p {
		p[i] = entry{fmt.Sprintf("%0200d", off+int64(i)), 0, 0o600}
	}
	return len(p), nil
}

type entry struct {
	name string
	size int64
	mode fs.FileMode
}

func (e entry) Name() string       { return e.name }
func (e entry) Size() int64        { return e.size }
func (e entry) Mode() fs.FileMode  { return e.mode }
func (e entry) ModTime() time.Time { return time.Time{} }
func (e entry) IsDir() bool        { return e.mode.IsDir() }
func (e entry) Sys() any           { return nil }

// pipe is a connection within the program. Unlike net.Pipe's, both ends can
// write before either reads, as SSH does.
func pipe() (a, b *pipeEnd) {
	there, back := newStream(), newStream()
	gone := make(chan struct{})
	end := sync.OnceFunc(func() {
		close(gone)
		there.close()
		back.close()
	})
	return &pipeEnd{in: back, out: there, gone: gone, end: end}, &pipeEnd{in: there, out: back, gone: gone, end: end}
}

type pipeEnd struct {
	net.Conn // nil: SSH needs no more than what is here
	in, out  *stream
	gone     chan struct{}
	end      func()
}

func (p *pipeEnd) Read(b []byte) (int, error)  { return p.in.read(b) }
func (p *pipeEnd) Write(b []byte) (int, error) { return p.out.write(b) }
func (p *pipeEnd) Close() error                { p.end(); return nil }
func (p *pipeEnd) LocalAddr() net.Addr         { return &net.TCPAddr{} }
func (p *pipeEnd) RemoteAddr() net.Addr        { return &net.TCPAddr{} }

// stream is one direction of a pipe.
type stream struct {
	mu     sync.Mutex
	more   *sync.Cond
	buf    bytes.Buffer
	closed bool
}

func newStream() *stream {
	s := new(stream)
	s.more = sync.NewCond(&s.mu)
	return s
}

func (s *stream) read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.buf.Len() == 0 && !s.closed {
		s.more.Wait()
	}
	return s.buf.Read(p)
}

func (s *stream) write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, net.ErrClosed
	}
	s.more.Broadcast()
	return s.buf.Write(p)
}

func (s *stream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.more.Broadcast()
}
