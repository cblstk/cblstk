package main

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"git.h0stb3rry.org/cblstk/cblstk/internal/web"
)

// unixPrefix starts a listen address that is a Unix socket's path.
const unixPrefix = "unix:"

// socketPath returns the path of a unix: listen address.
func socketPath(addr string) (string, bool) {
	return strings.CutPrefix(addr, unixPrefix)
}

// checkSocket checks a unix: listen address: an absolute, clean path, for
// a reverse proxy at public. Only the proxy may open the socket, and it
// passes on the client's address, which the login limiter trusts there.
func checkSocket(path string, public web.PublicURL) error {
	if public.IsZero() {
		return fmt.Errorf("listen address %q: a Unix socket is for a reverse proxy: set -public-url", unixPrefix+path)
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return fmt.Errorf("listen address %q: want an absolute, clean path", unixPrefix+path)
	}
	return nil
}

// listen listens on addr: host:port, or unix:<path> for a socket that
// group, the reverse proxy's, may open.
func listen(addr, group string) (net.Listener, error) {
	if path, ok := socketPath(addr); ok {
		return listenSocket(path, group)
	}
	return net.Listen("tcp", addr)
}

// listenSocket listens on a Unix socket at path, mode 0660 with group
// (which cblstk must be a member of), or 0600 with no group. A stale socket
// at path is replaced; anything else there is left alone.
func listenSocket(path, group string) (net.Listener, error) {
	gid, err := groupID(group)
	if err != nil {
		return nil, err
	}
	if err := removeStaleSocket(path); err != nil {
		return nil, err
	}
	// The socket is born 0600, before anyone else could connect; the
	// umask is the process's, and nothing else creates files yet.
	old := syscall.Umask(0o177)
	ln, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	if gid >= 0 {
		if err := shareSocket(path, group, gid); err != nil {
			_ = ln.Close()
			return nil, err
		}
	}
	return ln, nil
}

// groupID is the ID of group, or -1 for no group.
func groupID(group string) (int, error) {
	if group == "" {
		return -1, nil
	}
	g, err := user.LookupGroup(group)
	if err != nil {
		return -1, fmt.Errorf("socket group: %w", err)
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return -1, fmt.Errorf("socket group %s: %w", group, err)
	}
	return gid, nil
}

// shareSocket gives the socket at path to group gid, which may then open
// it.
func shareSocket(path, group string, gid int) error {
	if err := os.Chown(path, -1, gid); err != nil {
		return fmt.Errorf("socket group %s (is cblstk a member? SupplementaryGroups=): %w", group, err)
	}
	if err := os.Chmod(path, 0o660); err != nil {
		return fmt.Errorf("socket: %w", err)
	}
	return nil
}

// removeStaleSocket removes the socket a cblstk that did not shut down
// left at path. Anything that is not a socket is refused, never removed.
func removeStaleSocket(path string) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("socket: %w", err)
	case info.Mode().Type() != fs.ModeSocket:
		return fmt.Errorf("socket %s: something that is not a socket is there", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("socket: %w", err)
	}
	return nil
}
