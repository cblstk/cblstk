package systemd

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

// The environment the server's unit gives its supervisor. systemd sets the
// directories from StateDirectory= and RuntimeDirectory=, and NOTIFY_SOCKET
// for Type=notify; the unit sets CBLSTK_NODE_USER.
const (
	envWorld    = "STATE_DIRECTORY"
	envRuntime  = "RUNTIME_DIRECTORY"
	envNodeUser = "CBLSTK_NODE_USER"
	EnvNotify   = "NOTIFY_SOCKET"
)

// SupervisorFromEnv builds the supervisor for server id from its spec in the
// specs directory and from the unit's environment, read with getenv. The
// console accepts only the user named by CBLSTK_NODE_USER; without it, only
// the supervisor's own user, which is the node's under systemctl --user.
func SupervisorFromEnv(id int64, specs string, getenv func(string) string) (*Supervisor, error) {
	world, err := dirFromEnv(getenv, envWorld)
	if err != nil {
		return nil, err
	}
	runtime, err := dirFromEnv(getenv, envRuntime)
	if err != nil {
		return nil, err
	}
	uid, err := nodeUID(getenv(envNodeUser))
	if err != nil {
		return nil, err
	}
	spec, err := ReadSpec(specs, id)
	if err != nil {
		return nil, err
	}
	return &Supervisor{
		Spec:    spec,
		World:   world,
		Socket:  filepath.Join(runtime, SocketName),
		NodeUID: uid,
		Notify:  getenv(EnvNotify),
	}, nil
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
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return 0, fmt.Errorf("%s %s: uid %q: %w", envNodeUser, name, u.Uid, err)
	}
	return uid, nil
}
