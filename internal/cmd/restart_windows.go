//go:build windows

package cmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

// restart runs the Crush that args start in this console and exits with its
// status once it is done. Windows cannot replace a running process.
func restart(args, env []string) error {
	path, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	c := exec.CommandContext(context.Background(), path, args[1:]...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	c.Env = env
	err = c.Run()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		os.Exit(exitErr.ExitCode())
	}
	if err != nil {
		return err
	}
	os.Exit(0)
	return nil
}
