//go:build windows

package sdk

import (
	"context"
	"net/http"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// hideWindow keeps the server from opening a console window when the host
// application has none.
func hideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// askToStop asks the server to shut down, which it does once idle. Windows
// has no signal for a graceful stop, so a server that is still busy after
// a few seconds is killed.
func askToStop(ctx context.Context, c *Client, s *embeddedServer) {
	_ = c.do(ctx, http.MethodPost, "/control", nil, map[string]string{"command": "shutdown_if_idle"}, nil)
	select {
	case <-s.exited:
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		_ = s.cmd.Process.Kill()
	}
}
