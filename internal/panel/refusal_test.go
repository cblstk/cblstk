package panel

import (
	"errors"
	"fmt"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

func TestRefusal(t *testing.T) {
	cause := errors.New("open /secret: denied")
	tests := []struct {
		name string
		give error
		want string // "" for no refusal
	}{
		{name: "nil"},
		{name: "a failure", give: fmt.Errorf("edit server 1: %w", cause)},
		{name: "plain", give: fmt.Errorf("edit server 1: %w", ErrNotStopped), want: "the server must be stopped first"},
		{name: "problems", give: fmt.Errorf("create: %w", &ProblemsError{What: ErrInvalidServer, Problems: []string{"a", "b"}}), want: "invalid server: a; b"},
		{name: "who has the port", give: fmt.Errorf("create: %w", claim{port: 1}.clash(claim{name: "demo", port: 1})), want: "server port already taken: server demo has port 1"},
		{name: "a source without its cause", give: fmt.Errorf("create: %w", sourceError(cause)), want: ErrSource.Error()},
		{name: "a build", give: fmt.Errorf("x: %w", sourceError(loaders.ErrNoBuild)), want: loaders.ErrNoBuild.Error()},
		{name: "a loader", give: loaders.ErrUnknownLoader, want: "unknown loader"},
		{name: "busy", give: fmt.Errorf("delete server 1: %w", nodeapi.ErrBusy), want: nodeapi.ErrBusy.Error()},
		{name: "not newer", give: fmt.Errorf("edit: %w", fmt.Errorf("%w: fabric 26.4 7", ErrNotNewer)), want: ErrNotNewer.Error() + ": fabric 26.4 7"},
		{name: "not found", give: fmt.Errorf("server 9: %w", ErrNotFound), want: "server not found"},
		{name: "why not a pack", give: fmt.Errorf("create: %w", fmt.Errorf("%w: file %q", modrinth.ErrInvalidPack, "a")), want: modrinth.ErrInvalidPack.Error() + `: file "a"`},
		{name: "forbidden", give: ErrOwnerRole, want: ErrForbidden.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Refusal(tt.give)
			if got != tt.want || ok != (tt.want != "") {
				t.Errorf("Refusal(%v) = %q, %v; want %q", tt.give, got, ok, tt.want)
			}
		})
	}
	for _, err := range []error{ErrEULA, ErrUserNotFound, ErrNameTaken, ErrPortTaken, ErrDirTaken, ErrNotConfirmed, ErrOwnJar, ErrPackPending, ErrNotText,
		nodeapi.ErrRunning, nodeapi.ErrInvalidFilePath, nodeapi.ErrNoFile, nodeapi.ErrNotFile, nodeapi.ErrNotFolder,
		nodeapi.ErrFileExists, nodeapi.ErrFileChanged, nodeapi.ErrFileTooBig, nodeapi.ErrNoSpace} {
		if got, ok := Refusal(fmt.Errorf("x: %w", err)); !ok || got != err.Error() {
			t.Errorf("Refusal of %q = %q, %v", err, got, ok)
		}
	}
}
