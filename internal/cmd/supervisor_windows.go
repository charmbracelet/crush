//go:build windows

package cmd

import (
	"errors"
)

// execSupervisor has no Windows implementation: the rust value is
// ignored on Windows before this point, so reaching it is a bug.
func execSupervisor(bin string, argv []string) error {
	return errors.New("execSupervisor is not supported on Windows")
}
