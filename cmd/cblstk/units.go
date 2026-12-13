package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner/systemd"
)

// runUnits is cblstk units: it writes the files that run cblstk under
// systemd into an existing directory, overwriting files of the same name.
// make deploy writes deploy/ with it, and make dev-systemd a user unit.
func runUnits(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("units", stderr)
	modeName := fs.String("mode", "system", "the systemd manager: system, or user for development (systemctl --user)")
	binary := fs.String("binary", systemd.DefaultBinary, "the absolute path the cblstk binary is installed at")
	data := fs.String("data", systemd.DefaultData, "the absolute data directory; under the system manager, inside /var/lib")
	out := fs.String("out", "", "the directory to write the files to")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if *out == "" {
		fmt.Fprintln(stderr, "cblstk units: -out must name a directory")
		return exitUsage
	}
	mode, err := systemd.ParseMode(*modeName)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk units: %v\n", err)
		return exitUsage
	}
	files, err := systemd.Units(mode, *binary, *data)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk units: %v\n", err)
		return exitUsage
	}
	for _, f := range files {
		path := filepath.Join(*out, f.Name)
		if err := os.WriteFile(path, []byte(f.Content), 0o644); err != nil {
			fmt.Fprintf(stderr, "cblstk units: %v\n", err)
			return exitError
		}
		fmt.Fprintf(stdout, "wrote %s\n", path)
	}
	return exitOK
}
