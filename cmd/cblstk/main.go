// Command cblstk is the cblstk panel and node in one binary.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"git.h0stb3rry.org/cblstk/cblstk/internal/version"
	"git.h0stb3rry.org/cblstk/cblstk/internal/web"
)

// Exit codes.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// defaultAddr is loopback only: the panel serves plain HTTP, so it stays on
// loopback until -public-url puts it behind a TLS reverse proxy.
const defaultAddr = "127.0.0.1:8080"

const usage = `Usage: cblstk <command> [flags]

Commands:
  all       run the panel and a local node in one process
  panel     run the panel only
  node      run a node only
  server    add and list servers
  user      manage users and their roles on servers
  units     write the systemd unit files, the polkit rule and the sysusers file
  version   print version information
  help      show this help

Run "cblstk <command> -h" for a command's flags.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run executes the command line in args and returns the process exit code.
// Long-running commands stop when ctx is canceled.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	switch cmd := args[0]; cmd {
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	case "version":
		return runVersion(args[1:], stdout, stderr)
	case "all":
		return runAll(ctx, args[1:], stdout, stderr)
	case "server":
		return runServer(ctx, args[1:], stdout, stderr)
	case "user":
		return runUser(ctx, args[1:], stdout, stderr)
	case "units":
		return runUnits(args[1:], stdout, stderr)
	case "run-server": // run by a server's systemd unit, so not in the usage text
		return runRunServer(ctx, args[1:], stderr)
	case "panel", "node":
		fmt.Fprintf(stderr, "cblstk %s: not implemented yet (M1)\n", cmd)
		return exitUsage
	default:
		fmt.Fprintf(stderr, "cblstk: unknown command %q\n\n%s", cmd, usage)
		return exitUsage
	}
}

func runVersion(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("version", stderr)
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	fmt.Fprintln(stdout, version.Get())
	return exitOK
}

func runAll(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("all", stderr)
	addr := fs.String("addr", defaultAddr, "listen address: loopback only, unless -public-url is set")
	data := fs.String("data", defaultData, "data directory: the database and servers/")
	publicURL := fs.String("public-url", "", "the https:// URL a TLS reverse proxy serves the panel on, such as https://panel.example")
	socketGroup := fs.String("socket-group", "", "with -addr unix:<path>, the group that may open the socket: the reverse proxy's (cblstk must be a member)")
	runnerName := fs.String("runner", "process", "how servers run: process (children of cblstk), systemd (a unit and a user per server), or systemd-user (units under systemctl --user, for development)")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	kind, err := parseRunnerKind(*runnerName)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		return exitUsage
	}
	public, err := exposure(*addr, *publicURL)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		return exitUsage
	}
	if _, unix := socketPath(*addr); *socketGroup != "" && !unix {
		fmt.Fprintln(stderr, "cblstk all: -socket-group is for a Unix socket: -addr unix:<path>")
		return exitUsage
	}
	ln, err := listen(*addr, *socketGroup)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		return exitError
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	st, err := openStack(ctx, *data, kind, log)
	if err != nil {
		_ = ln.Close()
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "cblstk: serving the panel on %s\n", servedAt(ln.Addr(), public))
	// Part of setup, like openStack: it runs even if ctx is already done.
	// On an error it says nothing; the login page says the same.
	if has, err := st.accounts.HasUsers(context.WithoutCancel(ctx)); err == nil && !has {
		fmt.Fprintln(stdout, "cblstk: no users yet: create the first admin with cblstk user add -name <name> -admin")
	}
	code := exitOK
	if err := web.Serve(ctx, ln, public, st.panel, st.accounts, log); err != nil {
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		code = exitError
	}
	fmt.Fprintln(stdout, kind.shutdownMessage())
	if err := st.close(ctx); err != nil {
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		code = exitError
	}
	return code
}

func newFlagSet(cmd string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("cblstk "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// parseFlags parses args into fs. It returns ok false, with the exit code to
// use, when the command must stop: after -h, on a bad flag, or on stray
// arguments (no command takes positional arguments yet).
func parseFlags(fs *flag.FlagSet, args []string, stderr io.Writer) (code int, ok bool) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK, false
		}
		return exitUsage, false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "cblstk: %s takes no arguments\n", strings.TrimPrefix(fs.Name(), "cblstk "))
		return exitUsage, false
	}
	return exitOK, true
}

// exposure reads the public URL and checks the listen address addr
// against it.
func exposure(addr, publicURL string) (web.PublicURL, error) {
	public, err := web.ParsePublicURL(publicURL)
	if err != nil {
		return web.PublicURL{}, err
	}
	return public, checkListen(addr, public)
}

// servedAt says where the panel is: the listener's address, and the public
// URL if there is a reverse proxy.
func servedAt(addr net.Addr, public web.PublicURL) string {
	at := "http://" + addr.String()
	if addr.Network() == "unix" {
		at = unixPrefix + addr.String()
	}
	if public.IsZero() {
		return at
	}
	return at + " behind " + public.String()
}

// checkListen checks the listen address addr. Behind a reverse proxy at
// public, it may be any address, or a Unix socket (see checkSocket): the
// proxy terminates TLS. Without one, it must be loopback (see
// checkLoopback).
func checkListen(addr string, public web.PublicURL) error {
	if path, ok := socketPath(addr); ok {
		return checkSocket(path, public)
	}
	if public.IsZero() {
		return checkLoopback(addr)
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return fmt.Errorf("listen address %q: %w", addr, err)
	}
	return nil
}

// checkLoopback refuses listen addresses other machines can reach. The panel
// serves plain HTTP, so passwords and session cookies must not cross a
// network: it only listens on loopback.
func checkLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("listen address %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("listen address %q is not a loopback address; the panel serves plain HTTP and only listens on loopback, unless -public-url puts it behind a TLS reverse proxy", addr)
}
