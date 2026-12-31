package tools

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/permission"
)

type rootsContextKey struct{}

// WithRoots gives the tools run under ctx directories beyond the working
// directory that they read without asking, as a front end can add to a
// session.
func WithRoots(ctx context.Context, roots []string) context.Context {
	return context.WithValue(ctx, rootsContextKey{}, roots)
}

// inRoots reports whether path lies in one of the directories [WithRoots]
// gave ctx.
func inRoots(ctx context.Context, path string) bool { return rootOf(ctx, path) != "" }

// rootOf returns the directory [WithRoots] gave ctx that holds path, or "".
func rootOf(ctx context.Context, path string) string {
	roots, _ := ctx.Value(rootsContextKey{}).([]string)
	for _, root := range roots {
		if real, err := filepath.EvalSymlinks(root); err == nil {
			root = real
		}
		rel, err := filepath.Rel(root, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return root
		}
	}
	return ""
}

// askOutside asks the session for permission to act on a path outside the
// working directory and returns whether it was granted. A path in the
// directories the session was given beyond it is read without asking.
func askOutside(ctx context.Context, permissions permission.Service, req permission.CreatePermissionRequest) (bool, error) {
	if inRoots(ctx, req.Path) {
		return true, nil
	}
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
