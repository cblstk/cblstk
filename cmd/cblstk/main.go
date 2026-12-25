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
	"slices"
	"strings"
	"sync"
	"syscall"

	"git.h0stb3rry.org/cblstk/cblstk/internal/control"
	"git.h0stb3rry.org/cblstk/cblstk/internal/node"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/internal/release"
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
  server    create, edit, delete, add and list servers
  user      manage users and their roles on servers
  units     write the systemd unit files, the polkit rules and the sysusers file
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

// command runs one cblstk command with its arguments and returns the exit
// code.
type command func(ctx context.Context, args []string, stdout, stderr io.Writer) int

// commands are cblstk's commands, by name. run-server, run-files and
// set-limit are run by a server's systemd units, so the usage text leaves
// them out.
var commands = map[string]command{
	"version": func(_ context.Context, args []string, stdout, stderr io.Writer) int {
		return runVersion(args, stdout, stderr)
	},
	"all":    runAll,
	"server": runServer,
	"user":   runUser,
	"units": func(_ context.Context, args []string, stdout, stderr io.Writer) int {
		return runUnits(args, stdout, stderr)
	},
	"run-server": func(ctx context.Context, args []string, _, stderr io.Writer) int {
		return runRunServer(ctx, args, stderr)
	},
	"run-files": func(ctx context.Context, args []string, _, stderr io.Writer) int {
		return runRunFiles(ctx, args, stderr)
	},
	"set-limit": func(ctx context.Context, args []string, _, stderr io.Writer) int {
		return runSetLimit(ctx, args, stderr)
	},
	"panel": notYet("panel"),
	"node":  notYet("node"),
}

func notYet(name string) command {
	return func(_ context.Context, _ []string, _, stderr io.Writer) int {
		return usageError(stderr, "cblstk %s: not implemented yet (M1)\n", name)
	}
}

// run executes the command line in args and returns the process exit code.
// Long-running commands stop when ctx is canceled.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && slices.Contains([]string{"help", "-h", "-help", "--help"}, args[0]) {
		fmt.Fprint(stdout, usage)
		return exitOK
	}
	return dispatch(ctx, commands, "command", usage, args, stdout, stderr)
}

// dispatch runs the command of commands that args names. kind and usage are
// for the message if there is none.
func dispatch(ctx context.Context, commands map[string]command, kind, usage string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	cmd, ok := commands[args[0]]
	if !ok {
		return usageError(stderr, "cblstk: unknown %s %q\n\n%s", kind, args[0], usage)
	}
	return cmd(ctx, args[1:], stdout, stderr)
}

// usageError prints a message and returns exitUsage.
func usageError(stderr io.Writer, format string, a ...any) int {
	fmt.Fprintf(stderr, format, a...)
	return exitUsage
}

func runVersion(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("version", stderr)
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	fmt.Fprintln(stdout, version.Get())
	return exitOK
}

// allConfig is cblstk all's command line, checked.
type allConfig struct {
	addr        string
	data        string
	public      web.PublicURL
	socketGroup string
	kind        runnerKind
	backupMaxMB int
	updateCheck bool
}

// maxBackupMB bounds -backup-max-mb: 1 TiB.
const maxBackupMB = 1 << 20

// parseAll reads cblstk all's flags. ok is false, with the exit code, when
// they are wrong or the command must stop (see parseFlags).
func parseAll(args []string, stderr io.Writer) (cfg allConfig, code int, ok bool) {
	fs := newFlagSet("all", stderr)
	fs.StringVar(&cfg.addr, "addr", defaultAddr, "listen address: loopback only, unless -public-url is set; or unix:<path>, a socket for the proxy")
	fs.StringVar(&cfg.data, "data", defaultData, "data directory: the database and servers/")
	publicURL := fs.String("public-url", "", "the https:// URL a TLS reverse proxy serves the panel on, such as https://panel.example")
	fs.StringVar(&cfg.socketGroup, "socket-group", "", "with -addr unix:<path>, the group that may open the socket: the reverse proxy's (cblstk must be a member)")
	runnerName := fs.String("runner", "process", "how servers run: process (children of cblstk), systemd (a unit and a user per server), or systemd-user (units under systemctl --user, for development)")
	fs.IntVar(&cfg.backupMaxMB, "backup-max-mb", node.DefaultBackupMaxMB, "the most one backup may take, in MB")
	fs.BoolVar(&cfg.updateCheck, "update-check", true, "ask GitHub once a day if a new cblstk is out, and tell admins; only a release build asks")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return cfg, code, false
	}
	if cfg.backupMaxMB < 1 || cfg.backupMaxMB > maxBackupMB {
		return cfg, usageError(stderr, "cblstk all: -backup-max-mb %d: want 1 to %d\n", cfg.backupMaxMB, maxBackupMB), false
	}
	var err error
	if cfg.kind, err = parseRunnerKind(*runnerName); err != nil {
		return cfg, usageError(stderr, "cblstk all: %v\n", err), false
	}
	if cfg.public, err = exposure(cfg.addr, *publicURL); err != nil {
		return cfg, usageError(stderr, "cblstk all: %v\n", err), false
	}
	if _, unix := socketPath(cfg.addr); cfg.socketGroup != "" && !unix {
		return cfg, usageError(stderr, "cblstk all: -socket-group is for a Unix socket: -addr unix:<path>\n"), false
	}
	return cfg, exitOK, true
}

// releaseCheck is how the panel of build, with servers run as kind says,
// finds out about new releases, if on. A build that is no release never
// asks: it has no version to compare, and development stays off the network.
func releaseCheck(on bool, build string, kind runnerKind) panel.ReleaseCheck {
	running, err := release.Parse(build)
	if !on || err != nil {
		return panel.ReleaseCheck{}
	}
	return panel.ReleaseCheck{Source: release.NewClient(), Running: running, SystemInstall: kind == runSystemd}
}

func runAll(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cfg, code, ok := parseAll(args, stderr)
	if !ok {
		return code
	}
	ln, err := listen(cfg.addr, cfg.socketGroup)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		return exitError
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	st, err := openStack(ctx, cfg, releaseCheck(cfg.updateCheck, version.Get().Version, cfg.kind), log)
	if err != nil {
		_ = ln.Close()
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		return exitError
	}
	return serveAll(ctx, ln, st, cfg, stdout, stderr, log)
}

// serveAll serves the panel on ln until ctx ends, then shuts the stack
// down.
func serveAll(ctx context.Context, ln net.Listener, st *stack, cfg allConfig, stdout, stderr io.Writer, log *slog.Logger) int {
	fmt.Fprintf(stdout, "cblstk: serving the panel on %s\n", servedAt(ln.Addr(), cfg.public))
	// Part of setup, like openStack: it runs even if ctx is already done.
	// On an error it says nothing; the login page says the same.
	if has, err := st.accounts.HasUsers(context.WithoutCancel(ctx)); err == nil && !has {
		fmt.Fprintln(stdout, "cblstk: no users yet: create the first admin with cblstk user add -name <name> -admin")
	}
	// The backup schedule, the watch for releases and the CLI's socket end
	// with serving, before the node shuts down.
	besideCtx, endBeside := context.WithCancel(ctx)
	var beside sync.WaitGroup
	beside.Go(func() { st.panel.Schedule(besideCtx) })
	beside.Go(func() { st.panel.WatchReleases(besideCtx) })
	beside.Go(func() {
		if err := control.Serve(besideCtx, st.control, st.panel, log); err != nil {
			log.Error("the control socket: cblstk server create, edit, install and delete don't work", "err", err)
		}
	})
	code := exitOK
	if err := web.Serve(ctx, ln, cfg.public, st.panel, st.accounts, log); err != nil {
		fmt.Fprintf(stderr, "cblstk all: %v\n", err)
		code = exitError
	}
	endBeside()
	beside.Wait()
	fmt.Fprintln(stdout, cfg.kind.shutdownMessage())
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
