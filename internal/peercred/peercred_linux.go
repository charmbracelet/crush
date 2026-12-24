//go:build linux

package peercred

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func rawUID(raw syscall.RawConn) (int, error) {
	cred, err := ucred(raw)
	if err != nil {
		return 0, err
	}
	return int(cred.Uid), nil
}

func rawPID(raw syscall.RawConn) (int, error) {
	cred, err := ucred(raw)
	if err != nil {
		return 0, err
	}
	return int(cred.Pid), nil
}

func ucred(raw syscall.RawConn) (cred *unix.Ucred, err error) {
	ctrlErr := raw.Control(func(fd uintptr) {
		cred, err = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if ctrlErr != nil {
		return nil, ctrlErr
	}
	return cred, err
}
