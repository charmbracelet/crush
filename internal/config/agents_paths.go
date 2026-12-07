package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/home"
)

// projectAgentSubdirs lists the conventional subdirectories where
// project-level custom agents are discovered.
var projectAgentSubdirs = []string{".crush/agents"}

// GlobalAgentsDirs returns the default directories for custom agent
// definitions. CRUSH_AGENTS_DIR overrides the default location.
func GlobalAgentsDirs() []string {
	if crushAgents := os.Getenv("CRUSH_AGENTS_DIR"); crushAgents != "" {
		return []string{crushAgents}
	}

	return []string{filepath.Join(home.Config(), appName, "agents")}
}

// ProjectAgentsDirs returns the project directories in which Crush looks for
// custom agent definitions. It walks from cwd upward to the git working tree
// root (inclusive) so monorepo-level agents are found when the user is inside
// a subdirectory. The git-root path comes first and the working-directory path
// last, so a later-wins merge lets local agents override monorepo-level ones.
func ProjectAgentsDirs(cwd string) []string {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		abs = cwd
	}
	abs = filepath.Clean(abs)

	root := worktreeRoot(abs)
	if root == "" {
		root = abs
	} else {
		root = filepath.Clean(root)
		if !withinRoot(root, abs) {
			root = abs
		}
	}

	dirs := make([]string, 0, len(projectAgentSubdirs))
	seen := make(map[string]struct{})
	for dir := abs; ; dir = filepath.Dir(dir) {
		for _, sub := range projectAgentSubdirs {
			path := filepath.Join(dir, sub)
			if _, ok := seen[path]; ok {
				continue
			}
			seen[path] = struct{}{}
			dirs = append(dirs, path)
		}
		if dir == root {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
	}

	// The loop collected cwd first and the git root last. Reverse so the
	// last-wins merge gives local agents precedence.
	slices.Reverse(dirs)
	return dirs
}

// withinRoot reports whether path is root or lives beneath it.
func withinRoot(root, path string) bool {
	if root == path {
		return true
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
