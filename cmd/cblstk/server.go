package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

const serverUsage = `Usage: cblstk server <command> [flags]

Commands:
  create     create a server: its software is downloaded and installed
  edit       rename, upgrade or change a server
  install    install a server's software again, after a failed install
  delete     delete a server, its world and its backups
  versions   list the Minecraft versions a loader has
  add        add a server with a jar of its own
  list       list every server

create, edit, install and delete ask the running cblstk, so run them as the
user it runs as.

Run "cblstk server <command> -h" for a command's flags.
`

// serverCommands are the commands of cblstk server, by name.
var serverCommands = map[string]command{
	"create": runServerCreate, "edit": runServerEdit, "install": runServerInstall, "delete": runServerDelete,
	"versions": runServerVersions, "add": runServerAdd, "list": runServerList,
}

func runServer(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, serverUsage)
		return exitUsage
	}
	cmd, ok := serverCommands[args[0]]
	if !ok {
		return usageError(stderr, "cblstk: unknown server command %q\n\n%s", args[0], serverUsage)
	}
	return cmd(ctx, args[1:], stdout, stderr)
}

func runServerAdd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("server add", stderr)
	data := fs.String("data", defaultData, "data directory")
	name := fs.String("name", "", "server name: 1 to 32 of a-z, 0-9 and -")
	dir := fs.String("dir", "", "server directory inside <data>/servers (default <data>/servers/<name>)")
	jar := fs.String("jar", "", "server jar, a file name inside the server directory")
	java := fs.String("java", "java", "java binary")
	javaArgs := fs.String("java-args", "", "extra JVM arguments, separated by spaces")
	port := fs.Int("port", 25565, "the port in the server's server.properties")
	mem := fs.Int("mem", 2048, fmt.Sprintf("memory limit in MB, %d to %d", panel.MinMemMB, panel.MaxMemMB))
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	database, serversDir, err := openData(ctx, *data)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk server add: %v\n", err)
		return exitError
	}
	defer database.Close()

	serverDir := filepath.Join(serversDir, *name)
	if *dir != "" {
		if serverDir, err = filepath.Abs(*dir); err != nil {
			fmt.Fprintf(stderr, "cblstk server add: %v\n", err)
			return exitUsage
		}
	}
	srv, err := panel.NewStore(database).Add(ctx, serversDir, panel.NewServer{
		Name: *name, Dir: serverDir, Jar: *jar, JavaPath: *java,
		JavaArgs: strings.Fields(*javaArgs), Port: *port, MemLimitMB: *mem,
	})
	if err != nil {
		fmt.Fprintf(stderr, "cblstk server add: %v\n", err)
		if errors.Is(err, panel.ErrInvalidServer) {
			return exitUsage
		}
		return exitError
	}
	fmt.Fprintf(stdout, "added server %d %q in %s\n", srv.ID, srv.Name, srv.Dir)
	return exitOK
}

func runServerList(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("server list", stderr)
	data := fs.String("data", defaultData, "data directory")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	database, _, err := openData(ctx, *data)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk server list: %v\n", err)
		return exitError
	}
	defer database.Close()
	list, err := panel.NewStore(database).Servers(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "cblstk server list: %v\n", err)
		return exitError
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tSTATE\tMEM\tPORT\tDIR")
	for _, s := range list {
		fmt.Fprintf(tw, "%d\t%s\t%s\t%d\t%d\t%s\n", s.ID, s.Name, s.State, s.MemLimitMB, s.Port, s.Dir)
	}
	if err := tw.Flush(); err != nil {
		fmt.Fprintf(stderr, "cblstk server list: %v\n", err)
		return exitError
	}
	return exitOK
}
