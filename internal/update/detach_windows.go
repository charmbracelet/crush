//go:build windows

package update

import (
	"os"
	"os/exec"
)

// Windows runs no package managers in the background, as they cannot
// replace a running Crush there, and its locks end with the process that
// took them, so commands start as they are.

func detach(*exec.Cmd) {}

func inherit(*exec.Cmd, *os.File) {}
