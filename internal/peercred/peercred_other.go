//go:build !linux && !darwin && !freebsd

package peercred

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
)

func rawUID(syscall.RawConn) (int, error) {
	return 0, fmt.Errorf("peer credentials on %s: %w", runtime.GOOS, errors.ErrUnsupported)
}
