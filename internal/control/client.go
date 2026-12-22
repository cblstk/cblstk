package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"path/filepath"
	"syscall"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// socketFile is the socket's name in the data directory.
const socketFile = "control.sock"

// SocketPath is the control socket of the cblstk that runs on the data
// directory data.
func SocketPath(data string) string { return filepath.Join(data, socketFile) }

// pollEvery is how often WaitInstalled asks.
const pollEvery = 500 * time.Millisecond

var (
	// ErrNotRunning means nothing answers on the socket.
	ErrNotRunning = errors.New("cblstk isn't running on this data directory: start it first")
	// ErrInstallFailed means a server's download failed. The log has why.
	ErrInstallFailed = errors.New("the install failed: cblstk's log says why; try again with cblstk server install")
)

// Client asks the running cblstk.
type Client struct {
	http *http.Client
}

// NewClient returns a client of the cblstk that runs on the data directory
// data.
func NewClient(data string) *Client {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", SocketPath(data))
	}
	return &Client{http: &http.Client{Transport: &http.Transport{DialContext: dial}}}
}

// Create creates a server, and returns its id and directory. It may return
// both an id and an error: the server exists, but its install did not start.
func (c *Client) Create(ctx context.Context, cs panel.CreateServer) (id int64, dir string, err error) {
	a, err := c.ask(ctx, http.MethodPost, "/servers", cs)
	return a.ID, a.Dir, err
}

// Edit changes server id.
func (c *Client) Edit(ctx context.Context, id int64, e panel.Edit) error {
	_, err := c.ask(ctx, http.MethodPost, serverPath(id, "edit"), e)
	return err
}

// Install starts installing server id's software again.
func (c *Client) Install(ctx context.Context, id int64) error {
	_, err := c.ask(ctx, http.MethodPost, serverPath(id, "install"), nil)
	return err
}

// Delete deletes server id, once confirm is its name.
func (c *Client) Delete(ctx context.Context, id int64, confirm string) error {
	_, err := c.ask(ctx, http.MethodPost, serverPath(id, "delete"), deletion{Confirm: confirm})
	return err
}

// WaitInstalled waits until server id is not being installed any more, and
// returns ErrInstallFailed if that failed.
func (c *Client) WaitInstalled(ctx context.Context, id int64) error {
	for {
		a, err := c.ask(ctx, http.MethodGet, serverPath(id, "install"), nil)
		switch {
		case err != nil:
			return err
		case a.Failed:
			return ErrInstallFailed
		case !a.Installing:
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollEvery):
		}
	}
}

func serverPath(id int64, what string) string { return fmt.Sprintf("/servers/%d/%s", id, what) }

// ask sends body, if any, as JSON, and returns the answer: with the error it
// holds, if it holds one.
func (c *Client) ask(ctx context.Context, method, path string, body any) (answer, error) {
	req, err := newRequest(ctx, method, path, body)
	if err != nil {
		return answer{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return answer{}, unreachable(err)
	}
	defer func() { _ = resp.Body.Close() }()
	return readAnswer(resp)
}

func newRequest(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var send io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		send = bytes.NewReader(data)
	}
	return http.NewRequestWithContext(ctx, method, "http://cblstk"+path, send)
}

// unreachable says what to do about err, why no answer came.
func unreachable(err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		return ErrNotRunning
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("%w: run this as the user cblstk runs as", err)
	}
	return err
}

func readAnswer(resp *http.Response) (answer, error) {
	var a answer
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&a); err != nil {
		return answer{}, fmt.Errorf("cblstk's answer (%s): %w", resp.Status, err)
	}
	if a.Error != "" {
		return a, errors.New(a.Error)
	}
	if resp.StatusCode != http.StatusOK {
		return a, fmt.Errorf("cblstk answered %s", resp.Status)
	}
	return a, nil
}
