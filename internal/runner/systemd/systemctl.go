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

// unitID reads the server ID from a unit name UnitName made. Anything else,
// leading zeros and signs included, is not a server unit.
func unitID(unit string) (int64, bool) {
	s, ok := strings.CutPrefix(unit, unitPrefix)
	if !ok {
		return 0, false
	}
	s, ok = strings.CutSuffix(s, unitSuffix)
	if !ok || s == "" || s[0] < '1' || s[0] > '9' || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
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

// templateUnit is the server units' template, as systemctl cat names it.
const templateUnit = unitPrefix + unitSuffix

// CheckUnit makes sure the installed server unit runs cblstk run-server, and
// one that gets its spec and template from the node: a unit from before
// provision.sock passes -specs, which run-server no longer takes.
func (r *Runner) CheckUnit(ctx context.Context) error {
	out, err := r.systemctl(ctx, "cat", templateUnit)
	if err != nil {
		return fmt.Errorf("%s is not installed (cblstk units writes it): %w", templateUnit, err)
	}
	return checkExec(unitExec(out))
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

// checkExec checks a server unit's ExecStart fields.
func checkExec(fields []string) error {
	switch {
	case len(fields) < 2 || fields[1] != "run-server":
		return fmt.Errorf("%s does not run cblstk run-server: reinstall it (cblstk units)", templateUnit)
	case slices.Contains(fields, "-specs"):
		return fmt.Errorf("%s is from an older cblstk (it passes -specs): reinstall it (cblstk units)", templateUnit)
	}
	return nil
}
