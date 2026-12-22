package systemd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

const unitSuffix = ".service"

// UnitName is the name of server id's unit: cblstk-server@<id>.service.
func UnitName(id int64) string {
	return unitPrefix + strconv.FormatInt(id, 10) + unitSuffix
}

// FilesUnitName is the name of server id's files unit:
// cblstk-files@<id>.service.
func FilesUnitName(id int64) string {
	return filesUnitPrefix + strconv.FormatInt(id, 10) + unitSuffix
}

// unitID reads the server ID from a unit name UnitName made. A name it
// would not write, with leading zeros or a sign, is not a server unit.
func unitID(unit string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(unit, unitPrefix), unitSuffix), 10, 64)
	if err != nil || id < 1 || UnitName(id) != unit {
		return 0, false
	}
	return id, true
}

// systemctl runs systemctl with args, under the runner's manager.
func (r *Runner) systemctl(ctx context.Context, args ...string) (string, error) {
	if r.Mode == ModeUser {
		args = append([]string{"--user"}, args...)
	}
	run := r.Systemctl
	if run == nil {
		run = execSystemctl
	}
	return run(ctx, args...)
}

// execSystemctl runs the real systemctl and returns its standard output.
// Its error holds systemctl's message, the only clue the log gets.
func execSystemctl(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "SYSTEMD_COLORS=0", "SYSTEMD_PAGER=")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// parseShow reads systemctl show's Key=Value lines.
func parseShow(out string) map[string]string {
	props := map[string]string{}
	for line := range strings.Lines(out) {
		if key, value, ok := strings.Cut(strings.TrimRight(line, "\n"), "="); ok {
			props[key] = value
		}
	}
	return props
}

// unitStatus is one unit in systemctl list-units -o json.
type unitStatus struct {
	Unit   string `json:"unit"`
	Active string `json:"active"`
}

func parseUnitList(out string) ([]unitStatus, error) {
	var units []unitStatus
	if err := json.Unmarshal([]byte(out), &units); err != nil {
		return nil, fmt.Errorf("systemctl list-units: %w", err)
	}
	return units, nil
}

// unitExit reads how a unit's main process ended from systemctl show's
// ActiveState, ExecMainCode and ExecMainStatus. done is false while the
// unit has not ended. The code is the supervisor's exit code, or -1 when a
// signal ended it.
func unitExit(props map[string]string) (code int, done bool) {
	if state := props["ActiveState"]; state != "inactive" && state != "failed" {
		return 0, false
	}
	switch props["ExecMainCode"] {
	case "0": // it never ran
		return 0, true
	case "1": // CLD_EXITED
		status, err := strconv.Atoi(props["ExecMainStatus"])
		if err != nil {
			return -1, true
		}
		return status, true
	default: // killed or dumped by a signal
		return -1, true
	}
}

// The units' templates, as systemctl cat names them.
const (
	templateUnit      = unitPrefix + unitSuffix
	filesTemplateUnit = filesUnitPrefix + unitSuffix
	limitTemplateUnit = limitUnitPrefix + unitSuffix
)

// CheckUnit makes sure the installed server unit runs cblstk run-server -id
// %i, so each instance supervises the server its name gives, and that it
// gets its spec and template from the node: a unit from before
// provision.sock passes -specs, which run-server no longer takes. It makes
// sure the files unit runs cblstk run-files -id %i too, and the limit unit
// cblstk set-limit, for the runner's manager.
func (r *Runner) CheckUnit(ctx context.Context) error {
	if err := r.checkTemplate(ctx, templateUnit, serverExec); err != nil {
		return err
	}
	if err := r.checkTemplate(ctx, filesTemplateUnit, filesExec); err != nil {
		return err
	}
	return r.checkTemplate(ctx, limitTemplateUnit, []string{"set-limit", "-mode", r.Mode.String(), "-limit", "%i"})
}

// checkTemplate makes sure the installed template unit runs the cblstk
// binary with want.
func (r *Runner) checkTemplate(ctx context.Context, unit string, want []string) error {
	out, err := r.systemctl(ctx, "cat", unit)
	if err != nil {
		return fmt.Errorf("%s is not installed (cblstk units writes it): %w", unit, err)
	}
	return checkExec(unit, unitExec(out), want)
}

// unitExec reads the ExecStart in effect from systemctl cat's output, as
// fields: the last one, since a drop-in's ExecStart= with no value clears
// the ones before it.
func unitExec(out string) []string {
	var exec string
	for line := range strings.Lines(out) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "ExecStart="); ok {
			exec = v
		}
	}
	return strings.Fields(exec)
}

// What the units run after the cblstk binary: the supervisor, or the files
// helper, of the server the instance name gives.
var (
	serverExec = []string{"run-server", "-id", "%i"}
	filesExec  = []string{"run-files", "-id", "%i"}
)

// checkExec checks the ExecStart fields of unit, which must run want.
func checkExec(unit string, fields, want []string) error {
	switch {
	case slices.Contains(fields, "-specs"):
		return fmt.Errorf("%s is from an older cblstk (it passes -specs): reinstall it (cblstk units)", unit)
	case len(fields) == 0 || !slices.Equal(fields[1:], want):
		return fmt.Errorf("%s does not run cblstk %s: reinstall it (cblstk units)", unit, strings.Join(want, " "))
	}
	return nil
}
