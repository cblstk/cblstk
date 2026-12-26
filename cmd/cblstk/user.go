package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

const userUsage = `Usage: cblstk user <command> [flags]

Commands:
  add         add a user with a generated password, shown once
  list        list every user
  passwd      give a user a new generated password, shown once
  reset-totp  turn off a user's two-factor login
  disable     disable a user and end their sessions
  enable      enable a user
  grant       give a user a role on a server
  revoke      take a user's role on a server away

These act as an admin: whoever can run them can read the database anyway.
Run "cblstk user <command> -h" for a command's flags.
`

// userAction is a user command, run once its flags are parsed.
type userAction func(ctx context.Context, a *panel.Accounts, st *panel.Store, stdout io.Writer) error

// userCommands defines each user command's flags on fs and returns the
// command.
var userCommands = map[string]func(fs *flag.FlagSet) userAction{
	"add":        userAdd,
	"list":       userList,
	"passwd":     userPasswd,
	"reset-totp": userResetTOTP,
	"disable":    userSetDisabled(true),
	"enable":     userSetDisabled(false),
	"grant":      userGrant,
	"revoke":     userRevoke,
}

func runUser(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, userUsage)
		return exitUsage
	}
	define, ok := userCommands[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "cblstk: unknown user command %q\n\n%s", args[0], userUsage)
		return exitUsage
	}
	fs := newFlagSet("user "+args[0], stderr)
	data := fs.String("data", defaultData, "data directory")
	act := define(fs)
	if code, ok := parseFlags(fs, args[1:], stderr); !ok {
		return code
	}
	if err := runUserAction(ctx, *data, act, stdout); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		if errors.Is(err, panel.ErrInvalidUsername) || errors.Is(err, panel.ErrInvalidRole) {
			return exitUsage
		}
		return exitError
	}
	return exitOK
}

// runUserAction opens the accounts in the data directory and runs act.
func runUserAction(ctx context.Context, data string, act userAction, stdout io.Writer) error {
	database, _, err := openData(ctx, data)
	if err != nil {
		return err
	}
	defer database.Close()
	a, err := panel.NewAccounts(ctx, database)
	if err != nil {
		return err
	}
	return act(ctx, a, panel.NewStore(database), stdout)
}

func nameFlag(fs *flag.FlagSet) *string {
	return fs.String("name", "", "username")
}

func userAdd(fs *flag.FlagSet) userAction {
	name := nameFlag(fs)
	admin := fs.Bool("admin", false, "make the user an admin")
	return func(ctx context.Context, a *panel.Accounts, _ *panel.Store, stdout io.Writer) error {
		u, password, err := a.CreateUser(ctx, panel.CLI, *name, *admin)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "added user %q\npassword: %s\n", u.Username, password)
		return nil
	}
}

func userList(*flag.FlagSet) userAction {
	return func(ctx context.Context, a *panel.Accounts, _ *panel.Store, stdout io.Writer) error {
		list, err := a.Users(ctx, panel.CLI)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tADMIN\tDISABLED\tTOTP")
		for _, u := range list {
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", u.ID, u.Username, yesNo(u.Admin), yesNo(u.Disabled), yesNo(u.TOTP))
		}
		return tw.Flush()
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func userPasswd(fs *flag.FlagSet) userAction {
	name := nameFlag(fs)
	return func(ctx context.Context, a *panel.Accounts, _ *panel.Store, stdout io.Writer) error {
		u, err := a.UserByName(ctx, panel.CLI, *name)
		if err != nil {
			return err
		}
		password, err := a.ResetPassword(ctx, panel.CLI, u.ID)
		if err != nil {
			return err
		}
		gone := "sessions, passkeys and links to login providers"
		if u.NoPassword {
			gone = "sessions" // it had no passkeys, and keeps its link
		}
		fmt.Fprintf(stdout, "new password for %q, whose %s are gone\npassword: %s\n", u.Username, gone, password)
		return nil
	}
}

func userResetTOTP(fs *flag.FlagSet) userAction {
	name := nameFlag(fs)
	return func(ctx context.Context, a *panel.Accounts, _ *panel.Store, stdout io.Writer) error {
		u, err := a.UserByName(ctx, panel.CLI, *name)
		if err != nil {
			return err
		}
		if err := a.ResetTOTP(ctx, panel.CLI, u.ID); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "turned off two-factor login for %q\n", u.Username)
		return nil
	}
}

func userSetDisabled(disabled bool) func(fs *flag.FlagSet) userAction {
	done := map[bool]string{true: "disabled", false: "enabled"}[disabled]
	return func(fs *flag.FlagSet) userAction {
		name := nameFlag(fs)
		return func(ctx context.Context, a *panel.Accounts, _ *panel.Store, stdout io.Writer) error {
			u, err := a.UserByName(ctx, panel.CLI, *name)
			if err != nil {
				return err
			}
			if err := a.SetDisabled(ctx, panel.CLI, u.ID, disabled); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "%s user %q\n", done, u.Username)
			return nil
		}
	}
}

func userGrant(fs *flag.FlagSet) userAction {
	name := nameFlag(fs)
	server := fs.String("server", "", "server name")
	role := fs.String("role", "", "viewer, operator or owner")
	return func(ctx context.Context, a *panel.Accounts, st *panel.Store, stdout io.Writer) error {
		r, err := panel.ParseRole(*role)
		if err != nil {
			return err
		}
		srv, err := serverNamed(ctx, st, *server)
		if err != nil {
			return err
		}
		if err := a.GrantRole(ctx, panel.CLI, srv.ID, *name, r); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "granted %s on %q to %q\n", r, srv.Name, *name)
		return nil
	}
}

func userRevoke(fs *flag.FlagSet) userAction {
	name := nameFlag(fs)
	server := fs.String("server", "", "server name")
	return func(ctx context.Context, a *panel.Accounts, st *panel.Store, stdout io.Writer) error {
		srv, err := serverNamed(ctx, st, *server)
		if err != nil {
			return err
		}
		if err := a.RevokeRole(ctx, panel.CLI, srv.ID, *name); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "revoked %q's role on %q\n", *name, srv.Name)
		return nil
	}
}

// serverNamed returns the server called name.
func serverNamed(ctx context.Context, st *panel.Store, name string) (panel.Server, error) {
	list, err := st.Servers(ctx)
	if err != nil {
		return panel.Server{}, err
	}
	for _, s := range list {
		if s.Name == name {
			return s, nil
		}
	}
	return panel.Server{}, fmt.Errorf("server %q: %w", name, panel.ErrNotFound)
}
