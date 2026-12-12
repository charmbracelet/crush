package shell

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/crush/internal/filepathext"
	"mvdan.cc/sh/v3/interp"
)

// protectedError explains why a command touching path was refused.
func protectedError(path string) error {
	return fmt.Errorf("blocked: %s holds the user's logins and is managed by Crush; no command may read or change it", path)
}

// protectedHandler refuses any command whose expanded arguments name a
// protected file. It runs on each command as it executes, so ~, variables,
// globs, and wrappers have already been expanded.
func protectedHandler(protected func(string) bool) execMiddleware {
	return func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
		if protected == nil {
			return next
		}
		return func(ctx context.Context, args []string) error {
			dir := interp.HandlerCtx(ctx).Dir
			for _, arg := range args {
				// Check both a bare path and the value of a --flag=path.
				_, value, _ := strings.Cut(arg, "=")
				for _, candidate := range []string{arg, value} {
					if candidate == "" {
						continue
					}
					if path := filepathext.SmartJoin(dir, candidate); protected(path) {
						return protectedError(path)
					}
				}
			}
			return next(ctx, args)
		}
	}
}

// protectedOpenHandler refuses redirects to or from a protected file, which
// never reach the exec layer: `cat < file`, `echo x > file`.
func protectedOpenHandler(protected func(string) bool) interp.OpenHandlerFunc {
	open := interp.DefaultOpenHandler()
	if protected == nil {
		return open
	}
	return func(ctx context.Context, path string, flag int, perm os.FileMode) (io.ReadWriteCloser, error) {
		if full := filepathext.SmartJoin(interp.HandlerCtx(ctx).Dir, path); protected(full) {
			return nil, protectedError(full)
		}
		return open(ctx, path, flag, perm)
	}
}
