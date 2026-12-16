//go:build linux

package peercred

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func rawUID(raw syscall.RawConn) (uid int, err error) {
	ctrlErr := raw.Control(func(fd uintptr) {
		var cred *unix.Ucred
		cred, err = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if err == nil {
			uid = int(cred.Uid)
		}
	})
	if ctrlErr != nil {
		return 0, ctrlErr
	}
	return uid, err
}
