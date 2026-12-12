package fsext

import (
	"path/filepath"
	"slices"
)

// PathSet is a fixed set of files matched by physical path, so a symlink or
// a ../ spelling of a member matches it too.
type PathSet struct {
	paths []string
}

// NewPathSet returns a set of the given files, ignoring empty entries.
func NewPathSet(paths ...string) PathSet {
	var s PathSet
	for _, p := range paths {
		if p != "" {
			s.paths = append(s.paths, physical(p))
		}
	}
	return s
}

// Contains reports whether path names a member of the set.
func (s PathSet) Contains(path string) bool {
	return path != "" && len(s.paths) > 0 && slices.Contains(s.paths, physical(path))
}

// physical resolves symlinks in path, falling back to the cleaned absolute
// path for files that do not exist yet.
func physical(path string) string {
	if resolved, err := ResolvePath(path); err == nil {
		return resolved
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}
