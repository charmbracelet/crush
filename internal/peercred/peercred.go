// Package peercred looks up the user on the other end of a unix socket.
package peercred

import (
	"fmt"
	"net"
	"syscall"
)

// UID returns conn's peer uid, or [errors.ErrUnsupported] off Linux, macOS and FreeBSD.
func UID(conn net.Conn) (int, error) {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return 0, fmt.Errorf("unsupported connection type %T", conn)
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return 0, err
	}
	return rawUID(raw)
}
