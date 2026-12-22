package systemd

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// limitUnitPrefix starts every limit unit's name:
// cblstk-limit@<id>-<MB>.service.
const limitUnitPrefix = "cblstk-limit@"

// Limit is one server's memory limit, as a limit unit's instance name gives
// it: <id>-<MB>. The unit runs cblstk set-limit as root, and that name is
// all it takes from cblstk.
type Limit struct {
	ID int64
	MB int
}

// ParseLimit reads a limit as String writes it. Any other spelling, such as
// one with leading zeros or a sign, is not a limit.
func ParseLimit(s string) (Limit, error) {
	id, mb, _ := strings.Cut(s, "-")
	// A number that does not parse comes back as 0 or, out of range, as one
	// that is not spelled like s: no need to look at the errors.
	n, _ := strconv.ParseInt(id, 10, 64)
	m, _ := strconv.ParseInt(mb, 10, 32)
	l := Limit{ID: n, MB: int(m)}
	if n < 1 || m < 1 || l.String() != s {
		return Limit{}, fmt.Errorf("limit %q: want <server ID>-<MB>, such as 1-2560", s)
	}
	return l, nil
}

func (l Limit) String() string { return strconv.FormatInt(l.ID, 10) + "-" + strconv.Itoa(l.MB) }

// UnitName is the name of the unit that sets l:
// cblstk-limit@<id>-<MB>.service.
func (l Limit) UnitName() string { return limitUnitPrefix + l.String() + unitSuffix }

// ApplyLimit sets l on its server's unit, until the machine restarts: what
// the limit unit does.
func (r *Runner) ApplyLimit(ctx context.Context, l Limit) error {
	_, err := r.systemctl(ctx, "set-property", "--runtime", UnitName(l.ID), fmt.Sprintf("MemoryMax=%dM", l.MB), "MemorySwapMax=0")
	return err
}
