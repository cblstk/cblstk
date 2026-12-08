// Command cblstk is the cblstk panel and node in one binary.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"git.h0stb3rry.org/cblstk/cblstk/internal/version"
)

// Exit codes.
const (
	exitOK    = 0
	exitUsage = 2
)

const usage = `Usage: cblstk <command> [flags]

Commands:
  all       run the panel and a local node in one process
  panel     run the panel only
  node      run a node only
  version   print version information
  help      show this help
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes the command line in args and returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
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
	case "all", "panel", "node":
		fmt.Fprintf(stderr, "cblstk %s: not implemented yet (M1)\n", cmd)
		return exitUsage
	default:
		fmt.Fprintf(stderr, "cblstk: unknown command %q\n\n%s", cmd, usage)
		return exitUsage
	}
}

func runVersion(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cblstk version", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "cblstk: version takes no arguments")
		return exitUsage
	}
	fmt.Fprintln(stdout, version.Get())
	return exitOK
}
