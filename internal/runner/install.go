package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// install is an installer that has to run in a server's directory before the
// server starts: Forge's or NeoForge's.
type install struct {
	dir      string
	jar      string // the installer
	argsFile string // what it leaves for the server to start from
}

// pendingInstall returns the install the server of s, in dir, needs before
// it starts, or nil: it has no installer, or the installer has run there and
// what it left is still there.
func pendingInstall(dir string, s Spec) (*install, error) {
	if s.ArgsFile == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("installer: %w", err)
	}
	defer func() { _ = root.Close() }()
	ran, err := root.ReadFile(world.InstalledMarker)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("installer: %w", err)
	}
	if string(ran) == s.Jar && hasArgsFile(root, s.ArgsFile) {
		return nil, nil
	}
	return &install{dir: dir, jar: s.Jar, argsFile: s.ArgsFile}, nil
}

func hasArgsFile(root *os.Root, name string) bool {
	info, err := root.Stat(name)
	return err == nil && info.Mode().IsRegular()
}

// installerArgs is java's command line for the installer of s.
func installerArgs(s Spec) []string {
	return []string{maxHeap(s), "-jar", s.Jar, "--installServer"}
}

// finish checks what the installer left, and marks the directory so that it
// does not run again.
func (in *install) finish() error {
	root, err := os.OpenRoot(in.dir)
	if err != nil {
		return fmt.Errorf("installer: %w", err)
	}
	defer func() { _ = root.Close() }()
	if !hasArgsFile(root, in.argsFile) {
		return fmt.Errorf("the installer %s left no %s", in.jar, in.argsFile)
	}
	if err := root.WriteFile(world.InstalledMarker, []byte(in.jar), 0o644); err != nil {
		return fmt.Errorf("installer: %w", err)
	}
	return nil
}

// consoleText is err for the console, which every viewer reads: without the
// paths of this machine. Whoever gets the exit logs err whole.
func consoleText(err error) string {
	if e, ok := errors.AsType[*fs.PathError](err); ok {
		return fmt.Sprintf("installer: %s: %v", e.Op, e.Err)
	}
	return err.Error()
}
