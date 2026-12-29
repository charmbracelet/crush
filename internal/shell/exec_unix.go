//go:build !windows

package shell

import (
	"context"
	"fmt"
	"os/exec"
	"syscall"
	"time"

	"mvdan.cc/sh/v3/interp"
)

// isolateProcess sets SysProcAttr so the child runs in its own session,
// fully detached from Crush's controlling terminal. This prevents shells
// like zsh from grabbing the TTY for job control, which would cause
// "suspended (tty input)" and corrupt Bubble Tea's terminal rendering.
// It also prevents child processes from sending signals to Crush's process
// group. Processes that leave the group (setsid, a script's own &) can
// outlive their command, but interpreter & jobs stop when it returns.
func isolateProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
}

// processGroupExecHandler returns an ExecHandlerFunc that replaces
// interp.DefaultExecHandler with one that fully isolates child processes
// from Crush's session and controlling terminal.
//
// Without this, shells like zsh that enable job control when sourcing
// framework files will attempt to take over the TTY, causing SIGTTIN/SIGTTOU
// signals and corrupting the parent terminal state.
//
// The implementation mirrors interp.DefaultExecHandler but runs the command
// through [runProcessGroup].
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
		return exitStatusFromError(ctx, hc.Stderr, err)
	}
}

// runProcessGroup runs cmd in its own session and waits for it. When ctx
// ends it interrupts the whole process group, then kills it after
// killTimeout, so descendants die with the leader.
func runProcessGroup(ctx context.Context, cmd *exec.Cmd, killTimeout time.Duration) error {
	isolateProcess(cmd)

	// Bound how long Wait blocks after the process exits: a detached
	// descendant holding a stdio pipe open would otherwise hang us
	// forever. It is killTimeout + 1s rather than mvdan's bare
	// killTimeout, so on cancel the SIGKILL escalation below normally
	// closes the pipes before it expires.
	cmd.WaitDelay = waitDelay(killTimeout)

	if err := cmd.Start(); err != nil {
		return err
	}
	group := -cmd.Process.Pid
	leaderDone := make(chan struct{})
	cleanupDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(cleanupDone)
		if killTimeout <= 0 {
			_ = syscall.Kill(group, syscall.SIGKILL)
			return
		}

		if syscall.Kill(group, syscall.SIGINT) == syscall.ESRCH {
			return
		}
		timer := time.NewTimer(killTimeout)
		defer timer.Stop()
		select {
		case <-leaderDone:
			if syscall.Kill(group, 0) == syscall.ESRCH {
				return
			}
			<-timer.C
		case <-timer.C:
		}
		_ = syscall.Kill(group, syscall.SIGKILL)
	})

	err := cmd.Wait()
	close(leaderDone)
	// The leader can exit on SIGINT while descendants are still alive.
	// Keep the command tracked until escalation has run.
	if !stop() {
		<-cleanupDone
	}
	return err
}

// DetachProcess starts cmd in a session of its own, so what ends this
// process, or closes its terminal, leaves cmd running.
func DetachProcess(cmd *exec.Cmd) { isolateProcess(cmd) }
