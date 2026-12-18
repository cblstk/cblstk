package systemd

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

// The environment a server's units give cblstk run-server and run-files.
// systemd sets the
// directories from StateDirectory= and RuntimeDirectory=, and NOTIFY_SOCKET
// for Type=notify; the unit sets CBLSTK_NODE_USER.
const (
	envWorld    = "STATE_DIRECTORY"
	envRuntime  = "RUNTIME_DIRECTORY"
	envNodeUser = "CBLSTK_NODE_USER"
	EnvNotify   = "NOTIFY_SOCKET"
)

// Unit is what a server's unit tells the cblstk process it runs, run-server
// or run-files: the server, where its files are, and who may connect.
type Unit struct {
	ID      int64
	World   string // the server's world directory, its StateDirectory
	Runtime string // the unit's runtime directory, which holds its sockets
	NodeUID int    // the only user the unit's sockets accept
	Notify  string // systemd's notify socket; empty when systemd did not start it
}

// UnitFromEnv reads server id's unit from its environment, through getenv.
// Its sockets accept only the user named by CBLSTK_NODE_USER; without it,
// only this process's own user, which is the node's under systemctl --user.
func UnitFromEnv(id int64, getenv func(string) string) (Unit, error) {
	world, err := dirFromEnv(getenv, envWorld)
	if err != nil {
		return Unit{}, err
	}
	runtime, err := dirFromEnv(getenv, envRuntime)
	if err != nil {
		return Unit{}, err
	}
	uid, err := nodeUID(getenv(envNodeUser))
	if err != nil {
		return Unit{}, err
	}
	return Unit{ID: id, World: world, Runtime: runtime, NodeUID: uid, Notify: getenv(EnvNotify)}, nil
}

// dirFromEnv reads one absolute directory from the variable name. systemd
// joins several with ":"; the unit sets exactly one.
func dirFromEnv(getenv func(string) string, name string) (string, error) {
	dir := getenv(name)
	if !filepath.IsAbs(dir) || strings.Contains(dir, ":") {
		return "", fmt.Errorf("%s must be one absolute directory, got %q: run cblstk run-server from its systemd unit", name, dir)
	}
	return dir, nil
}

// nodeUID is the UID of the user named name, or this process's own UID when
// name is empty.
func nodeUID(name string) (int, error) {
	if name == "" {
		return os.Getuid(), nil
	}
	u, err := user.Lookup(name)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", envNodeUser, err)
	}
	return uidOf(u)
}

// uidOf is u's UID as a number. On Linux it always is one.
func uidOf(u *user.User) (int, error) {
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return 0, fmt.Errorf("%s %s: uid %q: %w", envNodeUser, u.Username, u.Uid, err)
	}
	return uid, nil
}
