//go:build darwin || linux || freebsd || netbsd || openbsd

package pinentry

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// ownTerminal is the terminal device Crush draws on, e.g. /dev/ttys003,
// or "" when it has none (a server, a test).
var ownTerminal = sync.OnceValue(func() string {
	out, err := exec.Command("ps", "-o", "tty=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(string(out))
	if name == "" || strings.Trim(name, "?") == "" {
		return ""
	}
	return filepath.Join("/dev", name)
})

// onOwnTerminal reports whether the process pid has Crush's terminal open,
// which a terminal pinentry does while it draws on it. gpg-agent starts
// pinentry detached, so its controlling terminal says nothing; its open
// files do.
func onOwnTerminal(ctx context.Context, pid int) bool {
	tty := ownTerminal()
	if tty == "" {
		return false
	}
	if fds, err := os.ReadDir(filepath.Join("/proc", strconv.Itoa(pid), "fd")); err == nil {
		for _, fd := range fds {
			if target, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "fd", fd.Name())); err == nil && target == tty {
				return true
			}
		}
		return false
	}
	// No /proc (macOS, the BSDs): ask lsof for the process's open files.
	out, err := exec.CommandContext(ctx, "lsof", "-w", "-a", "-p", strconv.Itoa(pid), "-Fn").Output()
	if err != nil && len(out) == 0 {
		return false
	}
	for line := range strings.Lines(string(out)) {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "n"); ok && name == tty {
			return true
		}
	}
	return false
}
