// Package unixsock says who is at the other end of a Unix socket.
package unixsock

import (
	"net"
	"syscall"
)

// Peer is who is at the other end of conn, from the kernel (SO_PEERCRED), so
// the peer cannot lie about it: for a connection made with Dial, the process
// that listens.
func Peer(conn *net.UnixConn) (*syscall.Ucred, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return nil, err
	}
	if credErr != nil {
		return nil, credErr
	}
	return cred, nil
}
