package web

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/web/static"
)

const (
	readHeaderTimeout = 10 * time.Second
	shutdownTimeout   = 10 * time.Second
	// consoleRecheck is how often an open console checks that its session
	// is live and its user may still see the server.
	consoleRecheck = time.Minute
)

func init() {
	// Go's built-in MIME table lacks .woff2, and /etc/mime.types differs between
	// machines. The only possible error is a malformed extension, so it is dropped.
	_ = mime.AddExtensionType(".woff2", "font/woff2")
}

// NewHandler returns the panel's HTTP handler for a listener on port. Every
// route is behind guard; every route but the login form and the static
// files needs a session.
func NewHandler(port string, p Panel, a Accounts, log *slog.Logger) http.Handler {
	return newHandler(port, p, a, log, consoleRecheck)
}

func newHandler(port string, p Panel, a Accounts, log *slog.Logger, recheck time.Duration) http.Handler {
	au := &auth{accounts: a, log: log}
	public, private := http.NewServeMux(), http.NewServeMux()
	au.register(public, private)
	(&pages{panel: p, accounts: a, auth: au, log: log, recheck: recheck}).register(private)
	(&account{accounts: a, log: log}).register(private)
	(&admin{accounts: a, log: log}).register(private)
	public.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(filesOnly{static.FS})))
	public.Handle("/", au.require(private))
	return guard(public, port)
}

// Serve serves the panel on ln until ctx is canceled, then shuts down
// gracefully, giving open requests up to shutdownTimeout to finish.
func Serve(ctx context.Context, ln net.Listener, p Panel, a Accounts, log *slog.Logger) error {
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	srv := &http.Server{
		Handler:           NewHandler(port, p, a, log),
		ReadHeaderTimeout: readHeaderTimeout,
	}
	// Every path below receives from errc exactly once, so the server
	// goroutine always exits.
	errc := make(chan error)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	shutdownErr := srv.Shutdown(shutdownCtx)
	serveErr := <-errc // Serve returns ErrServerClosed as soon as Shutdown starts
	if shutdownErr != nil {
		return fmt.Errorf("shutdown: %w", shutdownErr)
	}
	if !errors.Is(serveErr, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", serveErr)
	}
	return nil
}

// filesOnly hides directories, so the file server returns 404 instead of a listing.
type filesOnly struct {
	fs.FS
}

func (f filesOnly) Open(name string) (fs.File, error) {
	file, err := f.FS.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if info.IsDir() {
		_ = file.Close()
		return nil, fs.ErrNotExist
	}
	return file, nil
}
