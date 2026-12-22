package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/db"
	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/node"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// defaultData is the data directory for development; see CLAUDE.md.
const defaultData = "./dev-data"

// shutdownTimeout bounds stopping every server on exit. A server's stop
// escalates to SIGKILL within the stop timeout plus the kill grace.
const shutdownTimeout = runner.DefaultStopTimeout + runner.DefaultKillGrace + 10*time.Second

// openData makes sure the data directory exists, owner-only, with its
// servers directory, and opens the database in it. It returns the absolute
// servers directory.
func openData(ctx context.Context, dataDir string) (*sql.DB, string, error) {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, "", fmt.Errorf("data directory: %w", err)
	}
	servers := filepath.Join(abs, "servers")
	if err := os.MkdirAll(servers, 0o700); err != nil {
		return nil, "", fmt.Errorf("data directory: %w", err)
	}
	database, err := db.Open(ctx, filepath.Join(abs, "cblstk.db"))
	if err != nil {
		return nil, "", err
	}
	return database, servers, nil
}

// stack is the panel and a local node in one process, as cblstk all runs
// them.
type stack struct {
	db       *sql.DB
	node     *node.Local
	panel    *panel.Service
	accounts *panel.Accounts
}

// openStack opens the data directory and starts a local node with the
// runner kind and the panel on top of it, logging to log.
//
// It ignores ctx's cancellation: setup is short and runs to the end, so a
// Ctrl-C during it never cuts a migration or reconcile short; the caller
// then shuts down. The panel also records until close has the node close
// its watch, so it outlives ctx and gets the last stops.
func openStack(ctx context.Context, dataDir string, kind runnerKind, backupMaxMB int, log *slog.Logger) (*stack, error) {
	ctx = context.WithoutCancel(ctx)
	database, serversDir, err := openData(ctx, dataDir)
	if err != nil {
		return nil, err
	}
	data := filepath.Dir(serversDir)
	if err := prepareData(data); err != nil {
		_ = database.Close()
		return nil, err
	}
	accounts, err := panel.NewAccounts(ctx, database)
	if err != nil {
		_ = database.Close()
		return nil, err
	}
	r, err := newRunner(ctx, kind, data, log)
	if err != nil {
		_ = database.Close()
		return nil, err
	}
	nd, err := node.Open(ctx, r, node.Options{Servers: serversDir, Backups: filepath.Join(data, "backups"), BackupMaxMB: backupMaxMB, Log: log})
	if err != nil {
		_ = database.Close()
		return nil, err
	}
	svc, err := panel.New(ctx, database, nd, panel.Options{Servers: serversDir, Loaders: loaders.NewClient(), Log: log})
	if err != nil {
		_ = database.Close()
		return nil, err
	}
	return &stack{db: database, node: nd, panel: svc, accounts: accounts}, nil
}

// close stops every server, waits for the panel to record the last state
// changes, then closes the database.
func (s *stack) close(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	err := s.node.Shutdown(ctx)
	<-s.panel.Done()
	return errors.Join(err, s.db.Close())
}
