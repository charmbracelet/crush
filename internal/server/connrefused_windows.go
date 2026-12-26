//go:build windows

package server

import (
	"errors"

	"golang.org/x/sys/windows"
)

// IsConnRefused reports whether err is a refused connection. Windows reports
// WSAECONNREFUSED, which syscall.ECONNREFUSED never matches there.
func IsConnRefused(err error) bool {
	return errors.Is(err, windows.WSAECONNREFUSED)
}
