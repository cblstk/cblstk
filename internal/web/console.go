package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

const (
	// maxCommandMessage bounds a message from the browser. The node
	// accepts commands of up to 1 KiB; this leaves room for multi-byte text.
	maxCommandMessage = 4096
	// writeTimeout bounds one write to a browser that stopped reading.
	writeTimeout = 10 * time.Second
)

// console serves a server's console over a WebSocket. The browser gets the
// recent output, then live output, as binary messages of raw bytes, and
// panel notices as text messages. Each text message the browser sends is
// one console command. The connection closes normally when the output
// ends (the server stopped, or the browser fell behind); the browser then
// reconnects.
func (p *pages) console(w http.ResponseWriter, r *http.Request) {
	srv, ok := p.server(w, r)
	if !ok {
		return
	}
	// guard has already refused a foreign Host or Origin; Accept checks the
	// Origin against the Host again.
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept has answered the request
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(maxCommandMessage)

	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	history, live, err := p.panel.Console(ctx, srv.ID)
	if err != nil {
		p.log.Error("open console", "server_id", srv.ID, "err", err)
		_ = conn.Close(websocket.StatusInternalError, "console unavailable")
		return
	}
	go p.readCommands(ctx, cancel, conn, srv.ID)
	stream(ctx, conn, history, live)
}

// stream sends history, then live output until it ends (closing the
// connection normally), ctx ends or the browser stops taking it.
func stream(ctx context.Context, conn *websocket.Conn, history []byte, live <-chan []byte) {
	if len(history) > 0 && !send(ctx, conn, websocket.MessageBinary, history) {
		return
	}
	for {
		select {
		case chunk, open := <-live:
			if !open {
				_ = conn.Close(websocket.StatusNormalClosure, "console output ended")
				return
			}
			if !send(ctx, conn, websocket.MessageBinary, chunk) {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// readCommands passes each text message to the server as a command until
// the browser goes away, then cancels the console. A failed command is
// reported back as a notice; a binary message closes the connection.
func (p *pages) readCommands(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, id int64) {
	defer cancel()
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			_ = conn.Close(websocket.StatusUnsupportedData, "commands are text messages")
			return
		}
		if err := p.panel.SendCommand(ctx, id, string(data)); err != nil {
			if !send(ctx, conn, websocket.MessageText, []byte(p.commandNotice(id, err))) {
				return
			}
		}
	}
}

// commandNotice tells the browser why a command was not sent. A cause the
// user cannot act on goes to the log, not to the browser.
func (p *pages) commandNotice(id int64, err error) string {
	switch {
	case errors.Is(err, nodeapi.ErrInvalidCommand):
		return "command not sent: use one line of at most 1024 bytes, without control characters"
	case errors.Is(err, nodeapi.ErrNotRunning), errors.Is(err, nodeapi.ErrUnknownServer):
		return "command not sent: the server is not running"
	default:
		p.log.Error("send command", "server_id", id, "err", err)
		return "command not sent: internal error"
	}
}

// send writes one message, reporting false once the connection is gone.
func send(ctx context.Context, conn *websocket.Conn, typ websocket.MessageType, data []byte) bool {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return conn.Write(ctx, typ, data) == nil
}
