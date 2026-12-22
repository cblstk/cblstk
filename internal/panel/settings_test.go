package panel

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseSettings(t *testing.T) {
	tests := []struct {
		name         string
		giveSleep    string
		giveEvery    string
		giveKeep     string
		want         ServerSettings
		wantProblems []string // the start of each problem, in form order
	}{
		{name: "all off", giveSleep: "0", giveEvery: "0", giveKeep: "7", want: ServerSettings{BackupKeep: 7}},
		{name: "the highest", giveSleep: "1440", giveEvery: "168", giveKeep: "100", want: ServerSettings{SleepAfterMin: 1440, BackupEveryH: 168, BackupKeep: 100}},
		{name: "spaces around", giveSleep: " 10 ", giveEvery: "6\t", giveKeep: " 1", want: ServerSettings{SleepAfterMin: 10, BackupEveryH: 6, BackupKeep: 1}},
		{name: "sleep too long", giveSleep: "1441", giveEvery: "0", giveKeep: "7", wantProblems: []string{"Sleep after"}},
		{name: "negative sleep", giveSleep: "-1", giveEvery: "0", giveKeep: "7", wantProblems: []string{"Sleep after"}},
		{name: "backups too far apart", giveSleep: "0", giveEvery: "169", giveKeep: "7", wantProblems: []string{"Back up every"}},
		{name: "keep none", giveSleep: "0", giveEvery: "0", giveKeep: "0", wantProblems: []string{"Keep"}},
		{name: "keep too many", giveSleep: "0", giveEvery: "0", giveKeep: "101", wantProblems: []string{"Keep"}},
		{name: "not numbers", giveSleep: "ten", giveEvery: "1.5", giveKeep: "", wantProblems: []string{"Sleep after", "Back up every", "Keep"}},
		{name: "a number too big for an int", giveSleep: "99999999999999999999", giveEvery: "0", giveKeep: "7", wantProblems: []string{"Sleep after"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseSettings(tt.giveSleep, tt.giveEvery, tt.giveKeep)
			if len(tt.wantProblems) == 0 {
				if err != nil || got != tt.want {
					t.Errorf("ParseSettings = %+v, %v; want %+v", got, err, tt.want)
				}
				return
			}
			se, ok := errors.AsType[*ProblemsError](err)
			if !ok {
				t.Fatalf("ParseSettings error = %v, want a ProblemsError", err)
			}
			if !errors.Is(err, ErrInvalidSettings) {
				t.Errorf("error %v is not ErrInvalidSettings", err)
			}
			if len(se.Problems) != len(tt.wantProblems) {
				t.Fatalf("problems = %q, want %d starting %q", se.Problems, len(tt.wantProblems), tt.wantProblems)
			}
			for i, p := range se.Problems {
				if !strings.HasPrefix(p, tt.wantProblems[i]) {
					t.Errorf("problem %d = %q, want it to start %q", i, p, tt.wantProblems[i])
				}
			}
			if got != (ServerSettings{}) {
				t.Errorf("ParseSettings returned %+v with its error, want nothing", got)
			}
		})
	}
}

func TestSetSettings(t *testing.T) {
	f := newAccessFixture(t)
	ctx := t.Context()
	st := ServerSettings{SleepAfterMin: 10, BackupEveryH: 6, BackupKeep: 3}
	if err := f.svc.SetSettings(ctx, accessActors["owner"], 1, st); err != nil {
		t.Fatalf("SetSettings: %v", err)
	}
	srv, err := f.svc.Server(ctx, CLI, 1)
	if err != nil || srv.Settings != st {
		t.Errorf("stored settings = %+v, %v; want %+v", srv.Settings, err, st)
	}
	if got := scalar(t, f.db, `SELECT user_id || '|' || server_id || '|' || action || '|' || detail FROM audit_log`); got != "2|1|server_settings|sleep after 10 min, back up every 6 h, keep 3" {
		t.Errorf("audit row = %q", got)
	}
	if len(f.node.updates) != 1 || f.node.updates[0].SleepAfter != 10*time.Minute || f.node.updates[0].Port != 25565 {
		t.Errorf("UpdateServer of %+v, want server 1's spec, sleeping after 10 min", f.node.updates)
	}

	// Its next start carries them too.
	if err := f.svc.Start(ctx, CLI, 1); err != nil {
		t.Fatal(err)
	}
	if got := f.node.started[0].SleepAfter; got != 10*time.Minute {
		t.Errorf("started with SleepAfter %s, want 10m", got)
	}
}

func TestSetSettingsRefusesBadSettings(t *testing.T) {
	f := newAccessFixture(t)
	bad := ServerSettings{SleepAfterMin: 2000, BackupEveryH: -1, BackupKeep: 0}
	err := f.svc.SetSettings(t.Context(), CLI, 1, bad)
	se, ok := errors.AsType[*ProblemsError](err)
	if !ok || len(se.Problems) != 3 {
		t.Fatalf("SetSettings = %v, want all three problems", err)
	}
	if got := scalar(t, f.db, `SELECT sleep_after_min || '|' || backup_every_h || '|' || backup_keep FROM servers WHERE id = 1`); got != "0|0|7" {
		t.Errorf("stored settings = %s, want the defaults untouched", got)
	}
	if got := scalar(t, f.db, `SELECT count(*) FROM audit_log`); got != "0" {
		t.Errorf("%s audit rows, want none", got)
	}
	if len(f.node.updates) != 0 {
		t.Errorf("UpdateServer of %+v, want no call", f.node.updates)
	}
}

func TestSetSettingsKeepsThemWhenTheNodeFails(t *testing.T) {
	// The node gets them with the server's next start.
	f := newAccessFixture(t)
	f.node.err = errors.New("node gone")
	st := ServerSettings{SleepAfterMin: 5, BackupKeep: 7}
	if err := f.svc.SetSettings(t.Context(), CLI, 1, st); err != nil {
		t.Fatalf("SetSettings: %v, want nil: the settings are stored", err)
	}
	if srv, _ := f.svc.Server(t.Context(), CLI, 1); srv.Settings != st {
		t.Errorf("stored %+v, want %+v", srv.Settings, st)
	}
	if !strings.Contains(f.logs.String(), "node gone") {
		t.Errorf("log = %q, want the node's failure", f.logs.String())
	}
}

func TestProblemsError(t *testing.T) {
	err := &ProblemsError{What: ErrInvalidSettings, Problems: []string{"a", "b"}}
	if got := err.Error(); got != "invalid settings: a; b" {
		t.Errorf("Error() = %q", got)
	}
	if !slices.Equal(err.Problems, []string{"a", "b"}) {
		t.Error("problems changed")
	}
}
