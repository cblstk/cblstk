package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/control"
	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// These commands ask the running cblstk, which has the node: a second node
// would race the first one.

// defaultMemMB is a new server's memory unless -mem says otherwise.
const defaultMemMB = 4096

// newLoaders makes the client of the loaders' sites; tests replace it.
var newLoaders = loaders.NewClient

// errUsage marks a command line that can't be right: exitUsage.
var errUsage = errors.New("usage")

// ended prints err, if any, as cmd's, and returns the exit code it calls for.
func ended(stderr io.Writer, cmd string, err error) int {
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, errUsage):
		return usageError(stderr, "cblstk %s: %s\n", cmd, strings.TrimPrefix(err.Error(), errUsage.Error()+": "))
	}
	fmt.Fprintf(stderr, "cblstk %s: %v\n", cmd, err)
	return exitError
}

// parseLoader reads -loader.
func parseLoader(name string) (loaders.Loader, error) {
	l, err := loaders.ParseLoader(name)
	if err != nil {
		return "", fmt.Errorf("%w: -loader %q: want vanilla, fabric, paper, forge or neoforge", errUsage, name)
	}
	return l, nil
}

func runServerCreate(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("server create", stderr)
	data := fs.String("data", defaultData, "data directory of the running cblstk")
	name := fs.String("name", "", "server name: 1 to 32 of a-z, 0-9 and -")
	loader := fs.String("loader", "", "vanilla, fabric, paper, forge or neoforge")
	game := fs.String("version", "", "Minecraft version (see cblstk server versions)")
	mem := fs.Int("mem", defaultMemMB, fmt.Sprintf("memory limit in MB, %d to %d", panel.MinMemMB, panel.MaxMemMB))
	port := fs.Int("port", 25565, "the server's port")
	java := fs.String("java", "java", "java binary")
	javaArgs := fs.String("java-args", "", "extra JVM arguments, separated by spaces")
	owner := fs.String("owner", "", "username of its owner")
	eula := fs.Bool("accept-eula", false, "you accept the Minecraft EULA: https://aka.ms/MinecraftEULA")
	unstable := acceptUnstable(fs)
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	return ended(stderr, "server create", func() error {
		l, err := parseLoader(*loader)
		if err != nil {
			return err
		}
		if !*eula {
			return fmt.Errorf("%w: a server needs the Minecraft EULA accepted: read https://aka.ms/MinecraftEULA, then add -accept-eula", errUsage)
		}
		cs := panel.CreateServer{
			Name: *name, Loader: l, Game: *game, JavaPath: *java, JavaArgs: strings.Fields(*javaArgs),
			Port: *port, MemLimitMB: *mem, Owner: *owner, AcceptEULA: true, AcceptUnstable: *unstable,
		}
		c := control.NewClient(*data)
		id, dir, err := c.Create(ctx, cs)
		if id != 0 {
			fmt.Fprintf(stdout, "created server %d %q in %s\n", id, *name, dir)
		}
		if err != nil {
			return err
		}
		return waitInstalled(ctx, c, id, stdout)
	}())
}

// acceptUnstable adds the flag that takes a build which is not stable.
func acceptUnstable(fs *flag.FlagSet) *bool {
	return fs.Bool("accept-unstable", false, "install an alpha, beta or unrecommended build if the version has no stable one")
}

// waitInstalled waits for server id's install to end, and says so.
func waitInstalled(ctx context.Context, c *control.Client, id int64, stdout io.Writer) error {
	if err := c.WaitInstalled(ctx, id); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "installed")
	return nil
}

func runServerEdit(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("server edit", stderr)
	data := fs.String("data", defaultData, "data directory of the running cblstk")
	id := fs.Int64("id", 0, "the server's id (see cblstk server list)")
	name := fs.String("name", "", "a new name")
	game := fs.String("version", "", "upgrade to this Minecraft version, or to a newer build for its own")
	mem := fs.Int("mem", 0, fmt.Sprintf("memory limit in MB, %d to %d", panel.MinMemMB, panel.MaxMemMB))
	port := fs.Int("port", 0, "the server's port")
	java := fs.String("java", "", "java binary")
	unstable := acceptUnstable(fs)
	javaArgs := fs.String("java-args", "", `extra JVM arguments, separated by spaces; "" for none`)
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	var e panel.Edit
	changes := map[string]func(){
		"name": func() { e.Name = name }, "version": func() { e.Game = game }, "mem": func() { e.MemLimitMB = mem },
		"port": func() { e.Port = port }, "java": func() { e.JavaPath = java },
		"java-args": func() { e.JavaArgs = new(strings.Fields(*javaArgs)) },
	}
	fs.Visit(func(f *flag.Flag) {
		if change, ok := changes[f.Name]; ok {
			change()
		}
	})
	return ended(stderr, "server edit", func() error {
		if err := needID(*id); err != nil {
			return err
		}
		if e == (panel.Edit{}) {
			return fmt.Errorf("%w: nothing to change: add -name, -version, -mem, -port, -java or -java-args", errUsage)
		}
		e.AcceptUnstable = *unstable
		c := control.NewClient(*data)
		if err := c.Edit(ctx, *id, e); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "changed server %d\n", *id)
		if e.Game == nil {
			return nil
		}
		return waitInstalled(ctx, c, *id, stdout)
	}())
}

// needID refuses a command line without a server's id.
func needID(id int64) error {
	if id < 1 {
		return fmt.Errorf("%w: which server? Add -id (see cblstk server list)", errUsage)
	}
	return nil
}

func runServerInstall(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("server install", stderr)
	data := fs.String("data", defaultData, "data directory of the running cblstk")
	id := fs.Int64("id", 0, "the server's id (see cblstk server list)")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	return ended(stderr, "server install", func() error {
		if err := needID(*id); err != nil {
			return err
		}
		c := control.NewClient(*data)
		if err := c.Install(ctx, *id); err != nil {
			return err
		}
		return waitInstalled(ctx, c, *id, stdout)
	}())
}

func runServerDelete(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("server delete", stderr)
	data := fs.String("data", defaultData, "data directory of the running cblstk")
	id := fs.Int64("id", 0, "the server's id (see cblstk server list)")
	confirm := fs.String("confirm", "", "the server's name: its world and all its backups are deleted for good")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	return ended(stderr, "server delete", func() error {
		if err := needID(*id); err != nil {
			return err
		}
		if err := control.NewClient(*data).Delete(ctx, *id, *confirm); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "deleted server %d\n", *id)
		return nil
	}())
}

// runServerVersions asks the loader's site itself: it needs no cblstk.
func runServerVersions(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("server versions", stderr)
	loader := fs.String("loader", "", "vanilla, fabric, paper, forge or neoforge")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	return ended(stderr, "server versions", func() error {
		l, err := parseLoader(*loader)
		if err != nil {
			return err
		}
		list, err := newLoaders().Versions(ctx, l)
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, strings.Join(list, "\n"))
		return nil
	}())
}
