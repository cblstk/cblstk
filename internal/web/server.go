package web

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/httpserve"
	"git.h0stb3rry.org/cblstk/cblstk/web/static"
)

const (
	// consoleRecheck is how often an open console checks that its session
	// is live and its user may still see the server.
	consoleRecheck = time.Minute
)

func init() {
	// Go's built-in MIME table lacks these, and /etc/mime.types differs between
	// machines. The only possible error is a malformed extension, so it is dropped.
	_ = mime.AddExtensionType(".woff2", "font/woff2")
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// NewHandler returns the panel's HTTP handler for site. Every route is
// behind guard; every route but the login form and the static files needs
// a session.
func NewHandler(site Site, p Panel, a Accounts, log *slog.Logger) http.Handler {
	return newHandler(site, p, a, log, consoleRecheck)
}

func newHandler(site Site, p Panel, a Accounts, log *slog.Logger, recheck time.Duration) http.Handler {
	au := &auth{accounts: a, log: log, site: site}
	public, private := http.NewServeMux(), http.NewServeMux()
	au.register(public, private)
	(&pages{panel: p, accounts: a, auth: au, log: log, recheck: recheck}).register(private)
	ac := &account{accounts: a, log: log, site: site}
	ac.register(private)
	(&providerLogin{auth: au, account: ac}).register(public)
	(&admin{accounts: a, log: log}).register(private)
	(&providers{accounts: a, log: log, site: site}).register(private)
	(&alerts{panel: p, log: log}).register(private)
	(&offsites{panel: p, log: log}).register(private)
	public.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(filesOnly{static.FS})))
	// A service worker only speaks for the pages below its own address.
	public.HandleFunc("GET /worker.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, static.FS, "js/worker.js")
	})
	public.Handle("/", au.require(private))
	return guard(public, site)
}

// Serve serves the panel on ln, behind a TLS reverse proxy at public if it
// is not zero, until ctx is canceled, then shuts down gracefully, giving
// open requests some time to finish (see httpserve.Run). A Unix socket listener is
// for the proxy alone, so it needs public.
func Serve(ctx context.Context, ln net.Listener, public PublicURL, p Panel, a Accounts, log *slog.Logger) error {
	site, err := siteOf(ln.Addr(), public)
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	return httpserve.Run(ctx, ln, &http.Server{Handler: NewHandler(site, p, a, log)})
}

// siteOf is the Site of a panel listening at addr, behind public.
func siteOf(addr net.Addr, public PublicURL) (Site, error) {
	if addr.Network() == "unix" {
		if public.IsZero() {
			return Site{}, fmt.Errorf("the Unix socket %s is for a reverse proxy, and there is no public URL", addr)
		}
		return Site{Socket: true, Public: public}, nil
	}
	_, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return Site{}, err
	}
	return Site{Port: port, Public: public}, nil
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
