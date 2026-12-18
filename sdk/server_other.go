//go:build !windows

package sdk

import (
	"context"
	"os/exec"
	"syscall"
)

func hideWindow(*exec.Cmd) {}

// askToStop sends the server SIGTERM, on which it shuts down gracefully.
func askToStop(_ context.Context, _ *Client, s *embeddedServer) {
	_ = s.cmd.Process.Signal(syscall.SIGTERM)
}
