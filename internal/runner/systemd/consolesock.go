package systemd

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"sync"
	"syscall"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/console"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// writeTimeout bounds one write to the node. A node that stops reading is
// dropped, and the server's output never waits for it.
const writeTimeout = 10 * time.Second

// listenSocket listens on the Unix socket path, replacing a socket left
// by an earlier run but nothing else. Any user may connect; the server
// checks who did, with checkNode.
func listenSocket(path string) (*net.UnixListener, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode().Type() != fs.ModeSocket {
			return nil, fmt.Errorf("socket %s: exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("socket: %w", err)
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("socket: %w", err)
	}
	// The node runs as another user. Connecting needs write permission on
	// the socket; the peer check decides who stays.
	if err := os.Chmod(path, 0o666); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("socket: %w", err)
	}
	return ln, nil
}

// checkNode makes sure the node's user is at the other end of conn.
func checkNode(conn *net.UnixConn, nodeUID int) error {
	uid, err := peerUID(conn)
	if err != nil {
		return err
	}
	if uid != nodeUID {
		return fmt.Errorf("peer uid %d is not the node's", uid)
	}
	return nil
}

// consoleServer serves a server's console to the node, one connection at a
// time: the history, then live output; each line the node sends is a
// command. A new connection replaces the one before.
type consoleServer struct {
	ln      *net.UnixListener
	buf     *console.Buffer
	inst    runner.Instance
	nodeUID int
	log     *slog.Logger
	wg      sync.WaitGroup

	mu   sync.Mutex
	conn *net.UnixConn // the node's current connection
}

func newConsoleServer(ln *net.UnixListener, buf *console.Buffer, inst runner.Instance, nodeUID int, log *slog.Logger) *consoleServer {
	c := &consoleServer{ln: ln, buf: buf, inst: inst, nodeUID: nodeUID, log: log}
	c.wg.Go(c.accept)
	return c
}

// close stops accepting and waits for the connections to end. Call it after
// the buffer has ended, so the node gets the last output first.
func (c *consoleServer) close() {
	_ = c.ln.Close() // removes the socket file
	c.wg.Wait()
}

func (c *consoleServer) accept() {
	for {
		conn, err := c.ln.AcceptUnix()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			c.log.Warn("console socket", "err", err)
			time.Sleep(time.Second)
			continue
		}
		if err := checkNode(conn, c.nodeUID); err != nil {
			c.log.Warn("console: refused a connection", "err", err)
			_ = conn.Close()
			continue
		}
		c.replace(conn)
		c.wg.Go(func() { c.serve(conn) })
	}
}

// replace makes conn the node's connection and closes the one before.
func (c *consoleServer) replace(conn *net.UnixConn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		_ = c.conn.Close()
	}
	c.conn = conn
}

// serve sends the history and live output to conn until the output ends,
// conn fails, or the node sends a bad command.
func (c *consoleServer) serve(conn *net.UnixConn) {
	defer func() { _ = conn.Close() }()
	history, live, cancel := c.buf.Subscribe()
	defer cancel()
	c.wg.Go(func() {
		c.readCommands(conn)
		cancel() // ends the loop below
	})
	if !write(conn, history) {
		return
	}
	for chunk := range live {
		if !write(conn, chunk) {
			return
		}
	}
}

// maxLine bounds a line the node sends. It is more than a command
// (console.MaxCommand) and its newline, so a line too long for a command
// is read whole, then refused by ValidCommand: conn closes with nothing
// unread, and the node sees the connection end, not a reset.
const maxLine = 4096

// readCommands sends each line read from conn to the server, until conn
// ends or a line is not a valid command; then it closes conn.
func (c *consoleServer) readCommands(conn *net.UnixConn) {
	defer func() { _ = conn.Close() }()
	lines := bufio.NewScanner(conn)
	lines.Buffer(make([]byte, maxLine), maxLine)
	lines.Split(splitNewline)
	for lines.Scan() {
		cmd := lines.Text()
		if !console.ValidCommand(cmd) {
			c.log.Warn("console: refused an invalid command from the node")
			return
		}
		if err := c.inst.SendCommand(cmd); err != nil {
			c.log.Warn("console command", "err", err)
		}
	}
}

// splitNewline splits lines at "\n" and keeps everything else, a "\r"
// included, so ValidCommand sees it: bufio.ScanLines would drop it. A last
// line without a newline is not a command.
func splitNewline(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF {
		return len(data), nil, nil
	}
	return 0, nil, nil
}

func write(conn *net.UnixConn, p []byte) bool {
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err := conn.Write(p)
	return err == nil
}

// peerUID is the UID of the process at the other end of conn.
func peerUID(conn *net.UnixConn) (int, error) {
	cred, err := peerCred(conn)
	if err != nil {
		return -1, err
	}
	return int(cred.Uid), nil
}

// peerCred is who is at the other end of conn, from the kernel
// (SO_PEERCRED), so the peer cannot lie about it: for a connection made with
// Dial, the process that listens.
func peerCred(conn *net.UnixConn) (*syscall.Ucred, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return nil, err
	}
	if credErr != nil {
		return nil, credErr
	}
	return cred, nil
}
