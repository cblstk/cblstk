package systemd

import (
	"fmt"
	"net"
)

// notify sends state, such as READY=1, to systemd's notify socket at addr
// (sd_notify). An addr starting with "@" is in the abstract namespace, which
// Go handles. With no addr, systemd did not ask, and it does nothing.
func notify(addr, state string) error {
	if addr == "" {
		return nil
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: addr, Net: "unixgram"})
	if err != nil {
		return fmt.Errorf("notify: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte(state)); err != nil {
		return fmt.Errorf("notify: %w", err)
	}
	return nil
}
