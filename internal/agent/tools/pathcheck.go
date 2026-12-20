package tools

import (
	"context"
	"errors"

	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/permission"
)

// askOutside asks the session for permission to act on a path outside the
// working directory and returns whether it was granted.
func askOutside(ctx context.Context, permissions permission.Service, req permission.CreatePermissionRequest) (bool, error) {
	req.SessionID = GetSessionFromContext(ctx)
	if req.SessionID == "" {
		return false, errors.New("session ID is required for accessing paths outside working directory")
	}
	return permissions.Request(ctx, req)
}

// resolveTarget resolves path, which a tool is about to write, against root.
// real is the physical path to act on, so the write lands where the user
// approved even if path is a symlink. shown is what the permission prompt
// names and keys its grant on: path itself when it stays inside the root,
// the physical target when it escapes.
func resolveTarget(root fsext.Root, path string) (real, shown string) {
	real, inside := root.Resolve(path)
	if inside {
		return real, path
	}
	return real, real
}
