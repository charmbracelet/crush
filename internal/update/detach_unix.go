//go:build !windows

package update

import (
	"os"
	"os/exec"
	"syscall"
)

// detach starts cmd in a session of its own, away from the terminal of
// Crush: closing the terminal does not hang it up halfway through an
// install, and it cannot take the terminal over to ask something while
// Crush draws on it.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// inherit passes the update lock to cmd, which keeps it held until cmd
// exits, even when Crush exits first.
func inherit(cmd *exec.Cmd, held *os.File) {
	if held != nil {
		cmd.ExtraFiles = []*os.File{held}
	}
}
