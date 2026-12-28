//go:build !windows

package server

import (
	"errors"
	"syscall"
)

// IsConnRefused reports whether err is a refused connection.
func IsConnRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED)
}
