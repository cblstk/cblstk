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

// SupervisorFromEnv builds the supervisor for server id from the unit's
// environment, read with getenv. Its sockets accept only the user named by
// CBLSTK_NODE_USER; without it, only the supervisor's own user, which is the
// node's under systemctl --user.
func SupervisorFromEnv(id int64, getenv func(string) string) (*Supervisor, error) {
	env, err := readUnitEnv(getenv)
	if err != nil {
		return nil, err
	}
	return &Supervisor{ID: id, World: env.world, Runtime: env.runtime, NodeUID: env.nodeUID, Notify: env.notify}, nil
}

// FilesHelperFromEnv builds the files helper for server id from its unit's
// environment, read with getenv, as SupervisorFromEnv does.
func FilesHelperFromEnv(id int64, getenv func(string) string) (*FilesHelper, error) {
	env, err := readUnitEnv(getenv)
	if err != nil {
		return nil, err
	}
	return &FilesHelper{ID: id, World: env.world, Runtime: env.runtime, NodeUID: env.nodeUID, Notify: env.notify}, nil
}

// unitEnv is what a server's units tell the cblstk process they run.
type unitEnv struct {
	world, runtime string
	nodeUID        int
	notify         string
}

func readUnitEnv(getenv func(string) string) (unitEnv, error) {
	world, err := dirFromEnv(getenv, envWorld)
	if err != nil {
		return unitEnv{}, err
	}
	runtime, err := dirFromEnv(getenv, envRuntime)
	if err != nil {
		return unitEnv{}, err
	}
	uid, err := nodeUID(getenv(envNodeUser))
	if err != nil {
		return unitEnv{}, err
	}
	return unitEnv{world: world, runtime: runtime, nodeUID: uid, notify: getenv(EnvNotify)}, nil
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
