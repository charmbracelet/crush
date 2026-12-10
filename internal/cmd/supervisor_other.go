//go:build !windows

package cmd

import (
	"os"
	"syscall"
)

// execSupervisor replaces the current process image with the Rust
// supervisor binary. It only returns on failure.
func execSupervisor(bin string, argv []string) error {
	return syscall.Exec(bin, argv, os.Environ())
}
