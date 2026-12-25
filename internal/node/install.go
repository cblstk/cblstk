package node

import (
	"context"
	"crypto/sha1" // Mojang and the mavens publish nothing stronger
	"crypto/sha256"
	"crypto/sha512"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/version"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

const (
	// installMaxBytes caps one downloaded jar.
	installMaxBytes = 256 << 20
	// installTimeout bounds one download, its body included.
	installTimeout = 15 * time.Minute
	maxRedirects   = 5
	eulaFile       = "eula.txt"
)

// InstallServer starts downloading d into s's directory, inside the servers
// directory, and returns. The directory is made if it is missing, and an
// eula.txt that accepts the EULA is written if it has none. The jar replaces
// one of the same name only once it is whole and its hash is right. Backups
// reports how it went.
func (n *Local) InstallServer(_ context.Context, s nodeapi.Server, d nodeapi.Download) error {
	return n.startInstall(s, func() error { return n.install(s.Dir, d) })
}

// startInstall starts work, an install, on s.
func (n *Local) startInstall(s nodeapi.Server, work func() error) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	srv, err := n.idleServer(s.ID)
	if err != nil {
		return fmt.Errorf("install server %d: %w", s.ID, err)
	}
	n.startTask(srv, nodeapi.TaskInstall, nodeapi.BackupName{}, work)
	return nil
}

// install downloads d into dir. It leaves no part file behind, not even one
// of an install a crash cut short.
func (n *Local) install(dir string, d nodeapi.Download) (err error) {
	root, err := makeServerDir(n.cfg.servers, dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, removeParts(root), root.Close()) }()
	ctx, cancel := context.WithTimeout(n.background, n.cfg.installTimeout)
	defer cancel()
	body, err := n.fetch(ctx, d.URL(), nodeapi.Downloadable)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	if err := world.CopyFile(root, d.File(), 0o600, time.Now(), checked(ctx, body, d.Hash(), n.cfg.installMax)); err != nil {
		return fmt.Errorf("download %s: %w", d.URL(), err)
	}
	return acceptEULA(root)
}

// makeServerDir opens dir, which must be strictly inside servers, and makes
// it first if it is missing. No symlink leads it out of servers.
func makeServerDir(servers, dir string) (*os.Root, error) {
	rel, err := runner.RelDir(servers, dir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(servers)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(rel, 0o700); err != nil {
		return nil, err
	}
	return root.OpenRoot(rel)
}

// removeParts removes the part files directly in root.
func removeParts(root *os.Root) error {
	parts, err := fs.Glob(root.FS(), "*"+world.PartSuffix)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range parts {
		errs = append(errs, root.Remove(p))
	}
	return errors.Join(errs...)
}

// fetch asks for from and returns its body, which can be read until ctx
// ends. A redirect goes only where allowed says a download may start.
func (n *Local) fetch(ctx context.Context, from string, allowed func(*url.URL) bool) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", version.UserAgent)
	client := &http.Client{Transport: n.cfg.transport, CheckRedirect: checkRedirect(allowed)}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("get %s: %s", from, resp.Status)
	}
	return resp.Body, nil
}

// checkRedirect lets a download go only where allowed says one may start.
func checkRedirect(allowed func(*url.URL) bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		switch {
		case len(via) > maxRedirects:
			return fmt.Errorf("more than %d redirects", maxRedirects)
		case !allowed(req.URL):
			return fmt.Errorf("%w: a redirect to %s", nodeapi.ErrInvalidDownload, req.URL)
		}
		return nil
	}
}

// checked is body, a download until ctx ends, as long as it has at most max
// bytes and hashes to want.
func checked(ctx context.Context, body io.Reader, want string, max int64) io.Reader {
	return &checkedReader{r: body, cut: ctx.Err, left: max, want: want, sum: newHash(want)}
}

// newHash is the hash want is of: SHA-1, SHA-512, or else SHA-256.
func newHash(want string) hash.Hash {
	switch algorithm, _, _ := strings.Cut(want, ":"); algorithm {
	case "sha1":
		return sha1.New()
	case "sha512":
		return sha512.New()
	}
	return sha256.New()
}

// checkedReader reads r, and fails instead of ending when cut says that the
// download was cut short or when what it read is not what want says, or as
// soon as it is more than left bytes.
type checkedReader struct {
	r io.Reader
	// cut is asked at the end of r: a source may end the body cleanly when
	// it sees the node hang up, and half a file would pass for a whole one.
	cut  func() error
	left int64
	want string // an algorithm, a colon and the hash in hex; "" for anything
	sum  hash.Hash
}

func (c *checkedReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.sum.Write(p[:n]) // never fails
	c.left -= int64(n)
	switch {
	case c.left < 0:
		return 0, errors.New("the file is too big")
	case errors.Is(err, io.EOF) && c.cut() != nil:
		return 0, c.cut()
	case errors.Is(err, io.EOF) && c.want != "":
		if got := fmt.Sprintf("%x", c.sum.Sum(nil)); !strings.HasSuffix(c.want, ":"+got) {
			return 0, fmt.Errorf("the file's hash is %s, want %s", got, c.want)
		}
	}
	return n, err
}

// acceptEULA writes the eula.txt a server asks for, unless root has one.
func acceptEULA(root *os.Root) error {
	_, err := root.Lstat(eulaFile)
	if errors.Is(err, fs.ErrNotExist) {
		return world.CopyFile(root, eulaFile, 0o600, time.Now(), strings.NewReader("eula=true\n"))
	}
	return err
}
