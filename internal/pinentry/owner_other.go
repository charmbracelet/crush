//go:build !(darwin || linux || freebsd || netbsd || openbsd)

package pinentry

import "context"

// onOwnTerminal reports false: without a POSIX terminal there is nothing
// for a pinentry to draw on.
func onOwnTerminal(context.Context, int) bool { return false }
