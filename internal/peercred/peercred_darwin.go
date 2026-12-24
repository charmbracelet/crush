package peercred

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func rawPID(raw syscall.RawConn) (pid int, err error) {
	ctrlErr := raw.Control(func(fd uintptr) {
		pid, err = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	})
	if ctrlErr != nil {
		return 0, ctrlErr
	}
	return pid, err
}
