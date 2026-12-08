//go:build !windows

package cmd

import (
	"os/exec"
	"syscall"
)

// restart replaces this process with the Crush that args start, which keeps
// the terminal and everything waiting on this process in place. It returns
// only when it fails.
func restart(args, env []string) error {
	path, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, args, env)
}
