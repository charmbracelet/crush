//go:build !linux && !darwin

package peercred

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
)

func rawPID(syscall.RawConn) (int, error) {
	return 0, unsupported()
}

func unsupported() error {
	return fmt.Errorf("peer credentials on %s: %w", runtime.GOOS, errors.ErrUnsupported)
}
