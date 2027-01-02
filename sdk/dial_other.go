//go:build !windows

package sdk

import (
	"context"
	"net"
	"syscall"
)

func dialPipeContext(context.Context, string) (net.Conn, error) {
	return nil, syscall.EAFNOSUPPORT
}
