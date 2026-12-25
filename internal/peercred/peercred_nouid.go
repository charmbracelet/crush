//go:build !linux && !darwin && !freebsd

package peercred

import "syscall"

func rawUID(syscall.RawConn) (int, error) {
	return 0, unsupported()
}
