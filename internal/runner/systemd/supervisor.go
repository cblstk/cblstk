package systemd

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/console"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// SocketName is the console socket's name in the unit's runtime directory.
const SocketName = "console.sock"

// Supervisor runs one Minecraft server inside its systemd unit, as the
// server's user: cblstk run-server. It copies the template into the world,
// runs java there with the process runner, keeps the console history and
// serves the console to the node over a Unix socket.
type Supervisor struct {
	Spec    runner.Spec // as the node wrote it: Dir is the server's template
	World   string      // the server's world directory, its StateDirectory
	Socket  string      // where the console is served
	NodeUID int         // the only user the console accepts
	Notify  string      // systemd's notify socket; empty when systemd did not start it
	Log     *slog.Logger

	// KillGrace overrides the process runner's default, for tests.
	KillGrace time.Duration
}

// Run runs the server until it exits or ctx ends; then it stops the server
// as the process runner does ("stop", SIGTERM, SIGKILL) and waits for it.
// It returns the exit status for the supervisor to exit with: java's own,
// or 1 when a signal killed it.
func (s *Supervisor) Run(ctx context.Context) (int, error) {
	if err := CopyTemplate(s.Spec.Dir, s.World, s.Spec.Jar); err != nil {
		return 1, err
	}
	ln, err := listenConsole(s.Socket)
	if err != nil {
		return 1, err
	}
	spec := s.Spec
	spec.Dir = s.World
	proc := &runner.Process{Root: filepath.Dir(s.World), KillGrace: s.KillGrace}
	inst, err := proc.Start(ctx, spec)
	if err != nil {
		_ = ln.Close()
		return 1, err
	}
	buf := console.NewBuffer(console.HistorySize)
	srv := newConsoleServer(ln, buf, inst, s.NodeUID, s.log())
	pumped := make(chan struct{})
	go func() {
		defer close(pumped)
		for chunk := range inst.Output() {
			buf.Append(chunk)
		}
		buf.End()
	}()
	if err := notify(s.Notify, "READY=1"); err != nil {
		s.log().Warn("telling systemd the server started", "err", err)
	}
	code, err := s.wait(ctx, inst)
	<-pumped
	srv.close()
	return exitStatus(code), err
}

// wait waits for the server to exit; when ctx ends first, it stops it.
func (s *Supervisor) wait(ctx context.Context, inst runner.Instance) (int, error) {
	exited := make(chan struct{})
	go func() {
		_, _ = inst.Wait()
		close(exited)
	}()
	select {
	case <-exited:
	case <-ctx.Done():
		s.log().Info("stopping the server")
		_ = inst.Stop(context.Background()) // returns once it has exited
	}
	code, err := inst.Wait()
	if err != nil {
		return code, fmt.Errorf("server: %w", err)
	}
	return code, nil
}

func (s *Supervisor) log() *slog.Logger {
	if s.Log == nil {
		return slog.Default()
	}
	return s.Log
}

// exitStatus is what the supervisor exits with for java's exit code: the
// same code, or 1 when a signal killed java (code -1).
func exitStatus(code int) int {
	if code < 0 {
		return 1
	}
	return code
}
