//go:build !linux && !windows

package mcp

import "syscall"

// killWithParent is a no-op: only Linux can tie a child's life to its parent's.
func killWithParent(*syscall.SysProcAttr) {}
