package fsext

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// maxSymlinks bounds how many links ResolvePath follows, so a cycle fails.
const maxSymlinks = 255

var errTooManySymlinks = errors.New("too many levels of symbolic links")

// ResolvePath is like [filepath.EvalSymlinks] but also handles missing paths, dangling symlinks and junctions.
func ResolvePath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		switch {
		case filepath.VolumeName(path) != "":
			// Windows "C:foo" is relative to a per-drive directory we
			// cannot see; refuse it rather than guess.
			return "", fmt.Errorf("%s: drive-relative path", path)
		case path != "" && os.IsPathSeparator(path[0]):
			// Windows "\foo" is rooted on the current drive, as the OS
			// opens it, not below the working directory.
			path = filepath.VolumeName(wd) + path
		default:
			// Concatenate, since cleaning "link/.." as text disagrees with the OS.
			path = wd + string(filepath.Separator) + path
		}
	}
	// No EvalSymlinks shortcut: it treats a final Windows junction as ordinary.
	links := 0
	return resolvePath(path, &links)
}

// resolvePath walks the absolute path one component at a time, following links.
func resolvePath(path string, links *int) (string, error) {
	vol := filepath.VolumeName(path)
	resolved := vol + string(filepath.Separator)
	parts := strings.FieldsFunc(path[len(vol):], func(r rune) bool {
		return r == '/' || r == filepath.Separator
	})
	for _, part := range parts {
		switch part {
		case ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		next := filepath.Join(resolved, part)
		info, err := os.Lstat(next)
		if errors.Is(err, os.ErrNotExist) {
			// Keep walking so a later ".." still pops a physical directory.
			resolved = next
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode().IsRegular() || info.IsDir() {
			resolved = filepath.Join(resolved, diskName(resolved, part))
			continue
		}
		// Symlinks and Windows junctions; anything else fails Readlink and counts as outside.
		*links++
		if *links > maxSymlinks {
			return "", errTooManySymlinks
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			target = resolved + string(filepath.Separator) + target
		}
		resolved, err = resolvePath(target, links)
		if err != nil {
			return "", err
		}
	}
	return filepath.Clean(resolved), nil
}

// Root is a directory known both by the path it was given and by its
// physical path, so containment can be judged either way.
type Root struct {
	// Lexical is the absolute, cleaned path as given.
	Lexical string
	// Physical is Lexical with symlinks resolved, or empty if that failed.
	Physical string
}

// NewRoot resolves dir once; an unresolvable dir contains no physical path.
func NewRoot(dir string) Root {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = filepath.Clean(dir)
	}
	physical, err := ResolvePath(abs)
	if err != nil {
		physical = ""
	}
	return Root{Lexical: abs, Physical: physical}
}

// Rel returns path relative to the root, and whether it is inside, judging
// the path as text against Lexical and then Physical.
func (r Root) Rel(path string) (string, bool) {
	if rel, ok := within(r.Lexical, path); ok {
		return rel, true
	}
	return within(r.Physical, path)
}

// Resolve returns the physical path and whether it lies inside the physical
// root; a path that cannot be resolved is outside.
func (r Root) Resolve(path string) (physical string, inside bool) {
	resolved, err := ResolvePath(path)
	if err != nil {
		if abs, err := filepath.Abs(path); err == nil {
			return abs, false
		}
		return path, false
	}
	_, inside = within(r.Physical, resolved)
	return resolved, inside
}

// Scope returns the path a permission prompt shows and the path a grant
// covers: path and the root when inside, the physical target twice when not.
func (r Root) Scope(path string) (shown, scope string, inside bool) {
	resolved, inside := r.Resolve(path)
	if inside {
		return path, r.Lexical, true
	}
	return resolved, resolved, false
}

// Rebase returns a physical path below the root as the same path below
// Lexical, so output keeps the paths that were asked for; other paths are
// returned unchanged.
func (r Root) Rebase(physical string) string {
	rel, ok := within(r.Physical, physical)
	if !ok {
		return physical
	}
	return filepath.Join(r.Lexical, rel)
}

// within returns path relative to dir and whether it lies inside dir, as
// text; an empty dir contains nothing.
func within(dir, path string) (string, bool) {
	if dir == "" {
		return "", false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return rel, true
}
