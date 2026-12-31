package mcp

import "syscall"

// killWithParent has the kernel SIGKILL the child when the OS thread that started it exits, so a crashed Crush does not orphan it; never call it from a LockOSThread goroutine.
func killWithParent(attr *syscall.SysProcAttr) {
	attr.Pdeathsig = syscall.SIGKILL
}
