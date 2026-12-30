package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

const (
	// maxCommandMessage bounds a message from the browser. The node
	// accepts commands of up to 1 KiB; this leaves room for multi-byte text.
	maxCommandMessage = 4096
	// writeTimeout bounds one write to a browser that stopped reading.
	writeTimeout = 10 * time.Second
)

// serverConsole is the console's page, and for a browser that asks for a WebSocket
// at the same address, the console itself.
func (p *pages) serverConsole(w http.ResponseWriter, r *http.Request) {
	if isWebSocket(r) {
		p.console(w, r)
		return
	}
	if srv, ok := p.server(w, r); ok {
		p.frame.page(w, r, http.StatusOK, templates.Console(templates.ConsolePage{
			Server: p.head(r, srv), Console: consoleView(actor(r), srv),
		}))
	}
}

func consoleView(by panel.Actor, srv panel.Server) templates.ConsoleView {
	return templates.ConsoleView{URL: serverURL(srv.ID) + "/console", CanCommand: canOperate(by, srv)}
}

// canOperate says if by is offered to start, stop and back up srv, and to send it
// commands. The panel decides by itself.
func canOperate(by panel.Actor, srv panel.Server) bool {
	return panel.Can(by, srv.Role, panel.RoleOperator)
}

// console serves a server's console over a WebSocket. The browser gets the
// recent output, then live output, as binary messages of raw bytes, and
// panel notices as text messages. Each text message the browser sends is
// one console command. The connection closes normally when the output
// ends (the server stopped, or the browser fell behind), and the browser
// then reconnects. It closes with a policy violation, which tells the
// browser not to reconnect, once a check every p.recheck finds the session
// ended or the user no longer allowed to see the server.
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
	by := actor(r)
	history, live, err := p.panel.Console(ctx, by, srv.ID)
	if err != nil {
		p.log.Error("open console", "server_id", srv.ID, "err", err)
		_ = conn.Close(websocket.StatusInternalError, "console unavailable")
		return
	}
	go p.readCommands(ctx, cancel, conn, by, srv.ID)
	allowed := func(ctx context.Context) bool { return p.stillAllowed(ctx, r, srv.ID) }
	stream(ctx, conn, history, live, time.NewTicker(p.recheck), allowed)
}

// stillAllowed reports whether r's session is still live and its user may
// still see server id.
func (p *pages) stillAllowed(ctx context.Context, r *http.Request, id int64) bool {
	s, err := p.auth.session(ctx, r)
	if err != nil {
		return false
	}
	_, err = p.panel.Server(ctx, s.Actor(), id)
	return err == nil
}

// stream sends history, then live output until it ends (closing the
// connection normally), ctx ends or the browser stops taking it. On each
// tick of recheck it asks allowed, and closes the connection as a policy
// violation once the answer is no.
func stream(ctx context.Context, conn *websocket.Conn, history []byte, live <-chan []byte, recheck *time.Ticker, allowed func(context.Context) bool) {
	defer recheck.Stop()
	if len(history) > 0 && !send(ctx, conn, websocket.MessageBinary, history) {
		return
	}
	for {
		select {
		case <-recheck.C:
			if !allowed(ctx) {
				_ = conn.Close(websocket.StatusPolicyViolation, "logged out or no longer allowed")
				return
			}
		case chunk, open := <-live:
			if !forward(ctx, conn, chunk, open) {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// forward sends one chunk of live output, or closes the connection
// normally once the output has ended (open is false). It reports whether
// the connection is still worth streaming to.
func forward(ctx context.Context, conn *websocket.Conn, chunk []byte, open bool) bool {
	if !open {
		_ = conn.Close(websocket.StatusNormalClosure, "console output ended")
		return false
	}
	return send(ctx, conn, websocket.MessageBinary, chunk)
}

// readCommands passes each text message to the server as a command until
// the browser goes away, then cancels the console. A failed command is
// reported back as a notice; a binary message closes the connection.
func (p *pages) readCommands(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, by panel.Actor, id int64) {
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
		if err := p.panel.SendCommand(ctx, by, id, string(data)); err != nil {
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
	case errors.Is(err, panel.ErrForbidden):
		return "command not sent: your role on this server only lets you watch"
	case errors.Is(err, panel.ErrNotFound):
		return "command not sent: you no longer have access to this server"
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
