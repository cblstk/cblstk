// Package httpserve runs an HTTP server until it is told to stop.
package httpserve

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

const (
	readHeaderTimeout = 10 * time.Second
	shutdownTimeout   = 10 * time.Second
)

// Run serves srv on ln until ctx is canceled, then shuts down gracefully,
// giving open requests up to shutdownTimeout to finish.
func Run(ctx context.Context, ln net.Listener, srv *http.Server) error {
	srv.ReadHeaderTimeout = readHeaderTimeout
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
