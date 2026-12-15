package systemd

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func TestUnitName(t *testing.T) {
	if got := UnitName(12); got != "cblstk-server@12.service" {
		t.Errorf("UnitName(12) = %q", got)
	}
}

func TestUnitID(t *testing.T) {
	tests := []struct {
		unit   string
		want   int64
		wantOK bool
	}{
		{unit: "cblstk-server@1.service", want: 1, wantOK: true},
		{unit: "cblstk-server@4096.service", want: 4096, wantOK: true},
		{unit: "cblstk-server@0.service"},
		{unit: "cblstk-server@-1.service"},
		{unit: "cblstk-server@+1.service"},
		{unit: "cblstk-server@01.service"},
		{unit: "cblstk-server@x.service"},
		{unit: "cblstk-server@.service"},
		{unit: "cblstk-server@1.socket"},
		{unit: "cblstk-server@12"},
		{unit: "cblstk-server@1a.service"},
		{unit: "cblstk.service"},
		{unit: "other-server@1.service"},
		{unit: "cblstk-server@99999999999999999999.service"},
	}
	for _, tt := range tests {
		got, ok := unitID(tt.unit)
		if got != tt.want || ok != tt.wantOK {
			t.Errorf("unitID(%q) = %d, %t; want %d, %t", tt.unit, got, ok, tt.want, tt.wantOK)
		}
	}
}

func TestParseShow(t *testing.T) {
	got := parseShow("ActiveState=failed\nResult=exit-code\nExecMainStatus=3\nDescription=a=b\n\nnoise\n")
	want := map[string]string{"ActiveState": "failed", "Result": "exit-code", "ExecMainStatus": "3", "Description": "a=b"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseShow = %v, want %v", got, want)
	}
}

func TestParseUnitList(t *testing.T) {
	out := `[{"unit":"cblstk-server@1.service","load":"loaded","active":"active","sub":"running","description":"x"},` +
		`{"unit":"cblstk-server@2.service","load":"loaded","active":"failed","sub":"failed","description":"y"}]`
	got, err := parseUnitList(out)
	if err != nil {
		t.Fatalf("parseUnitList: %v", err)
	}
	want := []unitStatus{{Unit: "cblstk-server@1.service", Active: "active"}, {Unit: "cblstk-server@2.service", Active: "failed"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseUnitList = %+v, want %+v", got, want)
	}
	if got, err := parseUnitList("[]"); err != nil || len(got) != 0 {
		t.Errorf("parseUnitList([]) = %v, %v", got, err)
	}
	if _, err := parseUnitList("cblstk-server@1.service loaded active running"); err == nil {
		t.Error("parseUnitList of text: no error")
	}
}

func TestUnitExit(t *testing.T) {
	tests := []struct {
		name     string
		props    map[string]string
		wantCode int
		wantDone bool
	}{
		{name: "stopped cleanly", props: map[string]string{"ActiveState": "inactive", "ExecMainCode": "1", "ExecMainStatus": "0"}, wantCode: 0, wantDone: true},
		{name: "never ran", props: map[string]string{"ActiveState": "inactive", "ExecMainCode": "0", "ExecMainStatus": "0"}, wantCode: 0, wantDone: true},
		{name: "SIGTERM exit code", props: map[string]string{"ActiveState": "inactive", "ExecMainCode": "1", "ExecMainStatus": "143"}, wantCode: 143, wantDone: true},
		{name: "crashed", props: map[string]string{"ActiveState": "failed", "ExecMainCode": "1", "ExecMainStatus": "3"}, wantCode: 3, wantDone: true},
		{name: "killed", props: map[string]string{"ActiveState": "failed", "ExecMainCode": "2", "ExecMainStatus": "9"}, wantCode: -1, wantDone: true},
		{name: "dumped core", props: map[string]string{"ActiveState": "failed", "ExecMainCode": "3", "ExecMainStatus": "11"}, wantCode: -1, wantDone: true},
		{name: "unreadable status", props: map[string]string{"ActiveState": "failed", "ExecMainCode": "1", "ExecMainStatus": "x"}, wantCode: -1, wantDone: true},
		{name: "running", props: map[string]string{"ActiveState": "active"}},
		{name: "starting", props: map[string]string{"ActiveState": "activating"}},
		{name: "stopping", props: map[string]string{"ActiveState": "deactivating"}},
		{name: "no state", props: map[string]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, done := unitExit(tt.props)
			if code != tt.wantCode || done != tt.wantDone {
				t.Errorf("unitExit = %d, %t; want %d, %t", code, done, tt.wantCode, tt.wantDone)
			}
		})
	}
}

func TestSystemctlArguments(t *testing.T) {
	tests := []struct {
		mode Mode
		want []string
	}{
		{mode: ModeSystem, want: []string{"start", "cblstk-server@1.service"}},
		{mode: ModeUser, want: []string{"--user", "start", "cblstk-server@1.service"}},
	}
	for _, tt := range tests {
		var got []string
		r := &Runner{Mode: tt.mode, Systemctl: func(_ context.Context, args ...string) (string, error) {
			got = args
			return "", nil
		}}
		if _, err := r.systemctl(context.Background(), "start", "cblstk-server@1.service"); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("mode %d: systemctl %q, want %q", tt.mode, got, tt.want)
		}
	}
}

func TestExecSystemctlReportsStderr(t *testing.T) {
	if _, err := exec.LookPath("systemctl"); err != nil {
		t.Skip("no systemctl")
	}
	// A verb systemctl refuses: its message must reach the error, since that
	// is all the log gets.
	_, err := execSystemctl(context.Background(), "no-such-verb-cblstk")
	if err == nil || !strings.Contains(err.Error(), "systemctl no-such-verb-cblstk") || !strings.Contains(err.Error(), "Unknown command verb") {
		t.Errorf("execSystemctl = %v, want an error naming the command, with systemctl's message", err)
	}
}

// filesInstalled is the files unit as cblstk units writes it.
const filesInstalled = "# /etc/systemd/system/cblstk-files@.service\n[Service]\nExecStart=/usr/local/bin/cblstk run-files -id %i\n"

func TestRunnerCheckUnit(t *testing.T) {
	const (
		installed = "# /etc/systemd/system/cblstk-server@.service\n[Service]\nExecStart=/usr/local/bin/cblstk run-server -id %i\n"
		older     = "[Service]\nExecStart=/usr/local/bin/cblstk run-server -id %i -specs /var/lib/cblstk/specs\n"
		dropIn    = "# /etc/systemd/system/cblstk-server@.service.d/x.conf\n[Service]\nExecStart=\n"
	)
	tests := []struct {
		name    string
		out     string
		err     error
		wantErr string
	}{
		{name: "as cblstk units writes it", out: installed},
		{name: "a drop-in replaces ExecStart", out: older + dropIn + "ExecStart=/opt/cblstk run-server -id %i\n"},
		{name: "from before provision.sock", out: older, wantErr: "-specs"},
		{name: "a drop-in brings -specs back", out: installed + dropIn + "ExecStart=/opt/cblstk run-server -id %i -specs /srv\n", wantErr: "-specs"},
		{name: "not cblstk's unit", out: "[Service]\nExecStart=/bin/sh -c 'run-server'\n", wantErr: "does not run cblstk run-server"},
		{name: "no ExecStart", out: "[Service]\nType=notify\n", wantErr: "does not run cblstk run-server"},
		{name: "run-server without -id", out: "[Service]\nExecStart=/opt/cblstk run-server\n", wantErr: "does not run cblstk run-server -id %i"},
		{name: "every instance the same server", out: "[Service]\nExecStart=/opt/cblstk run-server -id 1\n", wantErr: "does not run cblstk run-server -id %i"},
		{name: "not installed", err: errors.New("No files found for cblstk-server@.service."), wantErr: "No files found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var asked [][]string
			r := &Runner{Mode: ModeSystem, Systemctl: func(_ context.Context, args ...string) (string, error) {
				asked = append(asked, args)
				if args[1] == "cblstk-files@.service" {
					return filesInstalled, nil
				}
				return tt.out, tt.err
			}}
			err := r.CheckUnit(context.Background())
			if len(asked) == 0 || !reflect.DeepEqual(asked[0], []string{"cat", "cblstk-server@.service"}) {
				t.Errorf("systemctl %q, want cat cblstk-server@.service first", asked)
			}
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("CheckUnit: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr) || !strings.Contains(err.Error(), "cblstk-server@.service")):
				t.Errorf("CheckUnit = %v, want an error naming the unit and %q", err, tt.wantErr)
			}
		})
	}
}

func TestRunnerCheckUnitChecksTheFilesUnit(t *testing.T) {
	const server = "[Service]\nExecStart=/usr/local/bin/cblstk run-server -id %i\n"
	tests := []struct {
		name    string
		out     string
		err     error
		wantErr string
	}{
		{name: "as cblstk units writes it", out: filesInstalled},
		{name: "not installed, as before M4", err: errors.New("No files found for cblstk-files@.service."), wantErr: "is not installed"},
		{name: "runs the supervisor", out: server, wantErr: "does not run cblstk run-files -id %i"},
		{name: "every instance the same server", out: "[Service]\nExecStart=/opt/cblstk run-files -id 1\n", wantErr: "does not run cblstk run-files -id %i"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var asked []string
			r := &Runner{Mode: ModeSystem, Systemctl: func(_ context.Context, args ...string) (string, error) {
				if args[1] == "cblstk-server@.service" {
					return server, nil
				}
				asked = args
				return tt.out, tt.err
			}}
			err := r.CheckUnit(context.Background())
			if !reflect.DeepEqual(asked, []string{"cat", "cblstk-files@.service"}) {
				t.Errorf("systemctl %q, want cat cblstk-files@.service", asked)
			}
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("CheckUnit: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr) || !strings.Contains(err.Error(), "cblstk-files@.service")):
				t.Errorf("CheckUnit = %v, want an error naming the unit and %q", err, tt.wantErr)
			}
		})
	}
}
