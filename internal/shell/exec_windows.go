//go:build windows

package shell

import (
	"context"
	"fmt"
	"os/exec"
	"time"

	"mvdan.cc/sh/v3/interp"
)

// processGroupExecHandler returns the Windows counterpart of the Unix
// handler. Windows has no process groups to signal, so cancellation kills
// the process directly. Unlike interp.DefaultExecHandler on Windows, it
// sets a WaitDelay, so a descendant still holding a stdio pipe open (a Git
// Bash script's background child, say) cannot block Wait forever.
func processGroupExecHandler(killTimeout time.Duration) interp.ExecHandlerFunc {
	return func(ctx context.Context, args []string) error {
		hc := interp.HandlerCtx(ctx)
		path, err := interp.LookPathDir(hc.Dir, hc.Env, args[0])
		if err != nil {
			fmt.Fprintln(hc.Stderr, err)
			return interp.ExitStatus(127)
		}

		cmd := exec.Cmd{
			Path:   path,
			Args:   args,
			Env:    execEnvList(hc.Env),
			Dir:    hc.Dir,
			Stdin:  hc.Stdin,
			Stdout: hc.Stdout,
			Stderr: hc.Stderr,
		}
		err = runProcessGroup(ctx, &cmd, killTimeout)
		// A killed process exits with a plain code on Windows, so report
		// the cancellation itself rather than that code.
		if err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		return exitStatusFromError(ctx, hc.Stderr, err)
	}
}

// runProcessGroup runs cmd and waits for it, killing it when ctx ends.
// Windows has no process groups to signal, so only the process itself is
// killed; WaitDelay keeps a descendant holding a pipe from blocking Wait.
func runProcessGroup(ctx context.Context, cmd *exec.Cmd, killTimeout time.Duration) error {
	cmd.WaitDelay = waitDelay(killTimeout)
	if err := cmd.Start(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	stop()
	return err
}

// DetachProcess does nothing on Windows: killing a process leaves those it
// started running, and one on another console could not write to this one.
func DetachProcess(*exec.Cmd) {}
