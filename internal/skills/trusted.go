package skills

import (
	"log/slog"
	"path/filepath"

	"github.com/charmbracelet/crush/internal/fsext"
)

// TrustedRoots returns physical skills roots, dropping project roots that lead outside projectDir; call it once at load.
func TrustedRoots(paths []string, projectDir string) []string {
	var project fsext.Root
	if projectDir != "" {
		project = fsext.NewRoot(projectDir)
	}
	roots := make([]string, 0, len(paths))
	for _, pth := range paths {
		root, err := fsext.ResolvePath(pth)
		if err != nil {
			slog.Warn("Skipping skills directory that cannot be resolved", "path", pth, "error", err)
			continue
		}
		if projectDir != "" && inProject(pth, project) {
			if _, inside := project.Rel(root); !inside {
				slog.Warn("Skipping project skills directory that leads outside the project", "path", pth, "target", root)
				continue
			}
		}
		roots = append(roots, root)
	}
	return roots
}

// inProject reports whether any parent directory of pth physically lies in project.
func inProject(pth string, project fsext.Root) bool {
	abs, err := filepath.Abs(pth)
	if err != nil {
		return false
	}
	for dir := filepath.Dir(abs); ; dir = filepath.Dir(dir) {
		if _, inside := project.Resolve(dir); inside {
			return true
		}
		if parent := filepath.Dir(dir); parent == dir {
			return false
		}
	}
}
