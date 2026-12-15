package systemd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// FilesName is the files socket's name in the files unit's runtime
// directory.
const FilesName = "files.sock"

// The exchange on files.sock. The helper greets with its version, the node
// answers with one request line: for pack, the helper writes the backup
// and closes the connection; for restore, the node writes the backup and
// closes its side, and the helper closes the connection once it has
// written the world. Only the unit's exit status says whether either
// worked.
const (
	filesGreeting = "cblstk-files 1\n"
	filesPack     = "pack\n"
	filesRestore  = "restore\n"
	maxFilesLine  = 16

	// filesIdle bounds each read and write of either side: a peer that
	// stalls fails the request instead of holding it until RuntimeMaxSec.
	filesIdle = 2 * time.Minute
)

// FilesHelper serves one request about a server's world, inside its files
// unit, as the server's user: cblstk run-files. It packs the world into a
// backup for the node, or restores one the node sends. cblstk itself never
// reads a world.
type FilesHelper struct {
	ID      int64
	World   string // the server's world directory, its StateDirectory
	Runtime string // the files unit's runtime directory, which holds files.sock
	NodeUID int    // the only user files.sock accepts
	Notify  string // systemd's notify socket; empty when systemd did not start it
	Log     *slog.Logger
}

// Run serves files.sock until the node has connected, then serves its one
// request. It returns when the request is done or ctx ends.
func (h *FilesHelper) Run(ctx context.Context) error {
	dir, err := os.OpenRoot(h.World)
	if err != nil {
		return fmt.Errorf("world: %w", err)
	}
	defer func() { _ = dir.Close() }()
	conn, err := h.accept(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	if err := serveFiles(conn, dir, h.log()); err != nil {
		return fmt.Errorf("files of server %d: %w", h.ID, errors.Join(ctx.Err(), err))
	}
	return nil
}

// accept serves files.sock until the node connects, then lets go of it:
// the helper serves one request.
func (h *FilesHelper) accept(ctx context.Context) (*net.UnixConn, error) {
	ln, err := listenSocket(filepath.Join(h.Runtime, FilesName))
	if err != nil {
		return nil, err
	}
	defer func() { _ = ln.Close() }() // removes the socket file
	defer context.AfterFunc(ctx, func() { _ = ln.Close() })()
	if err := notify(h.Notify, "READY=1"); err != nil {
		h.log().Warn("telling systemd the files helper is ready", "err", err)
	}
	conn, err := acceptNode(ln, h.NodeUID, h.log())
	if err != nil {
		return nil, fmt.Errorf("files: %w", errors.Join(ctx.Err(), err))
	}
	return conn, nil
}

func (h *FilesHelper) log() *slog.Logger { return orDefault(h.Log) }

// serveFiles greets the node on conn and serves its request about the
// world dir.
func serveFiles(conn net.Conn, dir *os.Root, log *slog.Logger) error {
	w := deadlineWriter{conn, filesIdle}
	if _, err := io.WriteString(w, filesGreeting); err != nil {
		return err
	}
	r := bufio.NewReader(idleReader{conn, filesIdle})
	line, err := readLine(r, maxFilesLine)
	if err != nil {
		return fmt.Errorf("request: %w", err)
	}
	switch line {
	case filesPack:
		return packTo(w, dir, log)
	case filesRestore:
		return world.Restore(r, dir)
	}
	return fmt.Errorf("request %q is neither pack nor restore", line)
}

// packTo writes the world dir to w as a backup.
func packTo(w io.Writer, dir *os.Root, log *slog.Logger) error {
	bw := bufio.NewWriterSize(w, 64<<10)
	if err := world.Pack(dir, bw, log); err != nil {
		return err
	}
	return bw.Flush()
}

// packFiles asks the files helper at the other end of conn for its world,
// and copies the backup to w until the helper closes the connection: the
// node's side of a pack. Only the unit's exit status says whether the
// backup is whole.
func packFiles(conn net.Conn, w io.Writer) error {
	r := bufio.NewReader(idleReader{conn, filesIdle})
	if err := request(conn, r, filesPack); err != nil {
		return err
	}
	if _, err := io.Copy(w, r); err != nil {
		return fmt.Errorf("files: pack: %w", err)
	}
	return nil
}

// restoreFiles sends the files helper at the other end of conn the backup
// r holds, and waits until the helper closes the connection: the node's
// side of a restore. Only the unit's exit status says whether it worked.
func restoreFiles(conn *net.UnixConn, backup io.Reader) error {
	r := bufio.NewReader(idleReader{conn, filesIdle})
	if err := request(conn, r, filesRestore); err != nil {
		return err
	}
	if _, err := io.Copy(deadlineWriter{conn, filesIdle}, backup); err != nil {
		return fmt.Errorf("files: restore: %w", err)
	}
	if err := conn.CloseWrite(); err != nil {
		return fmt.Errorf("files: restore: %w", err)
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		return fmt.Errorf("files: restore: %w", err)
	}
	return nil
}

// request reads the helper's greeting from r and sends it the request line.
func request(conn net.Conn, r *bufio.Reader, line string) error {
	greeting, err := readLine(r, maxFilesLine)
	if err != nil {
		return fmt.Errorf("files: greeting: %w", err)
	}
	if greeting != filesGreeting {
		return fmt.Errorf("files: greeting %q is not %q: are cblstk and its files unit the same version? (cblstk units)", greeting, filesGreeting)
	}
	if _, err := io.WriteString(deadlineWriter{conn, filesIdle}, line); err != nil {
		return fmt.Errorf("files: request: %w", err)
	}
	return nil
}

// Undumpable makes this process non-dumpable, so a process of the same
// user, such as the server's java beside a live backup, can't ptrace it or
// read its memory. cblstk run-files calls it before it serves.
func Undumpable() error {
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, syscall.PR_SET_DUMPABLE, 0, 0); errno != 0 {
		return fmt.Errorf("prctl(PR_SET_DUMPABLE): %w", errno)
	}
	return nil
}
