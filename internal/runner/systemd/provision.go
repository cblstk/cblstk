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
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// ProvisionName is the provisioning socket's name in the unit's runtime
// directory. The supervisor serves it while its unit starts, before java
// runs; the node hands it the server's spec and template there, so neither
// is ever readable by another server's user.
const ProvisionName = "provision.sock"

// The exchange on provision.sock. The supervisor asks with a request line,
// the node answers with a spec line and the template as a tar stream, and
// the supervisor says whether it set up its world. Every line is bounded.
const (
	provisionMagic = "cblstk-provision 2 " // and the version, which both sides must share
	maxRequestLine = 64
	maxResultLine  = 8
	resultOK       = "ok\n"
	resultError    = "error\n"

	// provisionIdle bounds the supervisor's wait for each read: a node that
	// stalls fails the start instead of holding it until TimeoutStartSec.
	provisionIdle = 30 * time.Second
	// requestTimeout bounds the node's wait for the request line.
	requestTimeout = 10 * time.Second
	// resultTimeout bounds the node's wait for the result, which comes once
	// the supervisor has written the last file.
	resultTimeout = time.Minute
)

// String is the need as the request line names it.
func (n need) String() string {
	if n == needJar {
		return "jar"
	}
	return "full"
}

// requestLine is the line a world that needs n asks with.
func requestLine(n need) string { return provisionMagic + n.String() + "\n" }

// requests are the request lines, and what the world that sends each needs.
var requests = map[string]need{requestLine(needAll): needAll, requestLine(needJar): needJar}

// parseRequest reads a request line.
func parseRequest(line string) (need, error) {
	n, ok := requests[line]
	if !ok {
		return n, fmt.Errorf("provision: request %q is not %sfull or jar: are cblstk and its server unit the same version? (cblstk units)", line, provisionMagic)
	}
	return n, nil
}

// readLine reads one line, its newline included, of at most limit bytes.
func readLine(r *bufio.Reader, limit int) (string, error) {
	line := make([]byte, 0, 64)
	for len(line) < limit {
		c, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		line = append(line, c)
		if c == '\n' {
			return string(line), nil
		}
	}
	return "", fmt.Errorf("a line longer than %d bytes", limit)
}

// Provision hands server s's spec and template to the supervisor at the
// other end of conn: the node's side of provision.sock. The caller has made
// sure the unit's own supervisor serves conn. It returns once the supervisor
// has set up its world, or failed to.
func Provision(conn net.Conn, s runner.Spec) error {
	if err := provision(conn, s); err != nil {
		return fmt.Errorf("provision server %d: %w", s.ID, err)
	}
	return nil
}

func provision(conn net.Conn, s runner.Spec) error {
	r := bufio.NewReader(conn)
	_ = conn.SetReadDeadline(time.Now().Add(requestTimeout))
	line, err := readLine(r, maxRequestLine)
	if err != nil {
		return fmt.Errorf("request: %w", err)
	}
	n, err := parseRequest(line)
	if err != nil {
		return err
	}
	spec, err := encodeSpec(s)
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(deadlineWriter{conn, writeTimeout}, 64<<10)
	if _, err := w.Write(spec); err != nil {
		return err
	}
	if err := packTemplate(w, s.Dir, s.Jar, n); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(resultTimeout))
	result, err := readLine(r, maxResultLine)
	if err != nil {
		return fmt.Errorf("result: %w", err)
	}
	if result != resultOK {
		return errors.New("the server's unit could not set up its world: its journal says why")
	}
	return nil
}

// deadlineWriter gives every write to conn the time d: a peer that stops
// reading is dropped.
type deadlineWriter struct {
	conn net.Conn
	d    time.Duration
}

func (w deadlineWriter) Write(p []byte) (int, error) {
	_ = w.conn.SetWriteDeadline(time.Now().Add(w.d))
	return w.conn.Write(p)
}

// idleReader gives every read from conn the time d.
type idleReader struct {
	conn net.Conn
	d    time.Duration
}

func (r idleReader) Read(p []byte) (int, error) {
	_ = r.conn.SetReadDeadline(time.Now().Add(r.d))
	return r.conn.Read(p)
}

// receive serves provision.sock at path until the node has handed over
// server id's spec and template, written into world: the supervisor's side.
// Connections from anyone but the node's user are closed unread. It answers
// the node ok or error, and returns the spec, whose Dir is still empty.
func receive(ctx context.Context, path string, world *os.Root, id int64, nodeUID int, log *slog.Logger) (runner.Spec, error) {
	n, err := worldNeed(world)
	if err != nil {
		return runner.Spec{}, err
	}
	ln, err := listenSocket(path)
	if err != nil {
		return runner.Spec{}, err
	}
	defer func() { _ = ln.Close() }() // removes the socket file
	defer context.AfterFunc(ctx, func() { _ = ln.Close() })()
	conn, err := acceptNode(ln, nodeUID, log)
	if err != nil {
		return runner.Spec{}, fmt.Errorf("provision: %w", errors.Join(ctx.Err(), err))
	}
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	spec, err := exchange(conn, world, id, n)
	result := resultOK
	if err != nil {
		result = resultError
	}
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, _ = io.WriteString(conn, result)
	if err != nil {
		return runner.Spec{}, fmt.Errorf("provision: %w", errors.Join(ctx.Err(), err))
	}
	return spec, nil
}

// acceptNode accepts connections on ln until one comes from the node's
// user, and closes every other one unread.
func acceptNode(ln *net.UnixListener, nodeUID int, log *slog.Logger) (*net.UnixConn, error) {
	for {
		conn, err := ln.AcceptUnix()
		if err != nil {
			return nil, err
		}
		if err := checkNode(conn, nodeUID); err != nil {
			log.Warn("refused a connection", "socket", ln.Addr().String(), "err", err)
			_ = conn.Close()
			continue
		}
		return conn, nil
	}
}

// exchange asks the node for what the world needs and writes it there.
func exchange(conn net.Conn, world *os.Root, id int64, n need) (runner.Spec, error) {
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := io.WriteString(conn, requestLine(n)); err != nil {
		return runner.Spec{}, err
	}
	r := bufio.NewReader(idleReader{conn, provisionIdle})
	line, err := readLine(r, maxSpecSize)
	if err != nil {
		return runner.Spec{}, fmt.Errorf("spec: %w", err)
	}
	spec, err := decodeSpec(line, id)
	if err != nil {
		return runner.Spec{}, err
	}
	if err := unpackTemplate(r, world, spec.Jar, n); err != nil {
		return runner.Spec{}, err
	}
	return spec, nil
}
