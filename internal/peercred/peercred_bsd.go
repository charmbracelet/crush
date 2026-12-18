//go:build darwin || freebsd

package peercred

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func rawUID(raw syscall.RawConn) (uid int, err error) {
	ctrlErr := raw.Control(func(fd uintptr) {
		var cred *unix.Xucred
		cred, err = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if err == nil {
			uid = int(cred.Uid)
		}
	})
	if ctrlErr != nil {
		return 0, ctrlErr
	}
	return uid, err
}
