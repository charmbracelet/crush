// Package peercred looks up the user and process on the other end of a unix socket.
package peercred

import (
	"fmt"
	"net"
	"syscall"
)

// UID returns conn's peer uid, or [errors.ErrUnsupported] off Linux, macOS and FreeBSD.
func UID(conn net.Conn) (int, error) {
	raw, err := rawConn(conn)
	if err != nil {
		return 0, err
	}
	return rawUID(raw)
}

// PID returns the process ID of the peer of conn, a unix socket connection, which the kernel reports even for a stopped peer.
// It returns an error wrapping [errors.ErrUnsupported] anywhere but Linux and macOS.
func PID(conn net.Conn) (int, error) {
	raw, err := rawConn(conn)
	if err != nil {
		return 0, err
	}
	return rawPID(raw)
}

func rawConn(conn net.Conn) (syscall.RawConn, error) {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return nil, fmt.Errorf("unsupported connection type %T", conn)
	}
	return sc.SyscallConn()
}
