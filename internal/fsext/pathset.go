package fsext

import (
	"errors"
	"path/filepath"
)

// ErrProtectedPath is the refusal for a file in a PathSet of protected files.
var ErrProtectedPath = errors.New("this file holds the user's logins and is managed by Crush; no tool may read or change it. Change settings in a crushrc or crush.json config file instead")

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
			s.paths = append(s.paths, absolute(p))
		}
	}
	return s
}

// Contains reports whether path names a member of the set. Members are
// resolved on each call, so one that becomes a symlink still matches.
func (s PathSet) Contains(path string) bool {
	if path == "" || len(s.paths) == 0 {
		return false
	}
	target := physical(path)
	for _, m := range s.paths {
		if target == m || target == physical(m) {
			return true
		}
	}
	return false
}

// physical resolves symlinks in path, falling back to the cleaned absolute
// path for files that do not exist yet.
func physical(path string) string {
	if resolved, err := ResolvePath(path); err == nil {
		return resolved
	}
	return absolute(path)
}

func absolute(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}
