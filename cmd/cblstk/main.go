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

// defaultAddr is loopback only: the panel has no authentication until M2.
const defaultAddr = "127.0.0.1:8080"

const usage = `Usage: cblstk <command> [flags]

Commands:
  all       run the panel and a local node in one process
  panel     run the panel only
  node      run a node only
  server    add and list servers
  user      manage users and their roles on servers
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
	addr := fs.String("addr", defaultAddr, "listen address, loopback only until auth lands in M2")
	data := fs.String("data", defaultData, "data directory: the database and servers/")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if err := checkLoopback(*addr); err != nil {
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		return exitUsage
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		return exitError
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	st, err := openStack(ctx, *data, log)
	if err != nil {
		_ = ln.Close()
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "cblstk: serving the panel on http://%s\n", ln.Addr())
	code := exitOK
	if err := web.Serve(ctx, ln, st.panel, log); err != nil {
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		code = exitError
	}
	fmt.Fprintln(stdout, "cblstk: stopping servers")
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

// checkLoopback refuses listen addresses other machines can reach. The panel
// has no authentication until M2, so it must only listen on loopback.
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
	return fmt.Errorf("listen address %q is not a loopback address; the panel has no authentication until M2", addr)
}
