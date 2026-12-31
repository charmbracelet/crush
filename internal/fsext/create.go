package fsext

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// ErrPathChanged reports that a path approved for writing no longer leads
// where it did: one of its components was replaced by a symlink or by
// something that is not a directory.
var ErrPathChanged = errors.New("path changed since it was approved")

// CreateNoFollow creates or truncates the file at physical, an absolute path
// already resolved by [ResolvePath], creating missing parent directories. It
// does not follow symlinks: the walk starts at the volume root and checks
// each component through the handle of the directory above it, so a
// component that is or becomes a link fails with [ErrPathChanged]. A failure
// leaves the file untouched, though parent directories created before it
// stay. The returned file is open for writing.
//
// Directories the process may search but not read, such as a 0711 /home,
// cannot be held open; the walk steps past them by path to the next
// directory it can open, and checks by path that the way there has no links.
// Past two or more consecutive such directories that check is not pinned to
// a handle, so a writer inside them who swaps a component with precise
// timing could still redirect the walk. When the file's own directory, or the
// root as on Android, cannot be opened, the file is opened by path after the
// same check.
func CreateNoFollow(physical string, perm os.FileMode) (*os.File, error) {
	f, err := createNoFollow(physical, perm)
	if !errors.Is(err, os.ErrPermission) {
		return f, err
	}
	if resolved, resolveErr := ResolvePath(physical); resolveErr != nil || resolved != filepath.Clean(physical) {
		return nil, err
	}
	return openChildFile(byPath{}, physical, perm)
}

// fileOpener is what openChildFile needs of a directory.
type fileOpener interface {
	OpenFile(name string, flag int, perm os.FileMode) (*os.File, error)
	Lstat(name string) (os.FileInfo, error)
}

// byPath opens files by their whole path rather than in a held directory.
type byPath struct{}

func (byPath) OpenFile(name string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(name, flag, perm)
}

func (byPath) Lstat(name string) (os.FileInfo, error) { return os.Lstat(name) }

func createNoFollow(physical string, perm os.FileMode) (*os.File, error) {
	physical = filepath.Clean(physical)
	if !filepath.IsAbs(physical) {
		return nil, fmt.Errorf("%s: path is not absolute", physical)
	}
	vol := filepath.VolumeName(physical)
	parts := strings.FieldsFunc(physical[len(vol):], func(r rune) bool {
		return r == '/' || r == filepath.Separator
	})
	if len(parts) == 0 {
		return nil, fmt.Errorf("%s: path names no file", physical)
	}
	volRoot := vol + string(filepath.Separator)

	// A volume root cannot itself be a link. One that cannot be opened, such
	// as some UNC shares, fails closed.
	dir, err := os.OpenRoot(volRoot)
	if err != nil {
		return nil, fmt.Errorf("open volume root of %s: %w", physical, err)
	}
	dirs := parts[:len(parts)-1]
	for i := 0; i < len(dirs); {
		next, err := openChildDir(dir, dirs[i])
		if errors.Is(err, os.ErrPermission) {
			next, i, err = reanchor(dir, volRoot, dirs, i, err)
		} else {
			i++
		}
		dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	defer dir.Close()
	return openChildFile(dir, parts[len(parts)-1], perm)
}

// openChildDir opens the directory name inside parent, creating it if it is
// missing. The entry must be a real directory, and the opened handle must be
// that entry: os.Root follows links that stay inside it, so a link swapped
// in after the check would otherwise go unnoticed.
func openChildDir(parent *os.Root, name string) (*os.Root, error) {
	entry, err := parent.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		if err := parent.Mkdir(name, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		entry, err = parent.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if entry.Mode().Type() != os.ModeDir {
		return nil, fmt.Errorf("%s: %w", name, ErrPathChanged)
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if err := sameDir(child, entry, name); err != nil {
		child.Close()
		return nil, err
	}
	return child, nil
}

// reanchor steps past dirs[i], a directory inside parent that exists but
// cannot be opened, by opening the first directory below it that can be,
// by path. It returns that directory and the index of the component after
// it. openErr is returned if dirs[i] is not a real directory or nothing
// below it can be opened.
func reanchor(parent *os.Root, volRoot string, dirs []string, i int, openErr error) (*os.Root, int, error) {
	skipped, err := parent.Lstat(dirs[i])
	if err != nil || skipped.Mode().Type() != os.ModeDir {
		return nil, 0, openErr
	}
	for j := i + 1; j < len(dirs); j++ {
		path := volRoot + filepath.Join(dirs[:j+1]...)
		dir, err := os.OpenRoot(path)
		if errors.Is(err, os.ErrPermission) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		// The path was followed by name, so check that no component on the
		// way, including the skipped ones, is a link (ResolvePath needs only
		// search permission), and then that the handle is the real directory
		// there. Resolving first means a link present for the open and
		// swapped back out before the resolve is still caught by the Lstat.
		// These are lookups by path, not handles: a writer inside the
		// skipped directories who swaps with precise timing could still get
		// past them.
		resolved, err := ResolvePath(path)
		if err == nil && resolved != path {
			err = fmt.Errorf("%s: %w", path, ErrPathChanged)
		}
		var entry os.FileInfo
		if err == nil {
			entry, err = os.Lstat(path)
		}
		if err == nil && entry.Mode().Type() != os.ModeDir {
			err = fmt.Errorf("%s: %w", path, ErrPathChanged)
		}
		if err == nil {
			err = sameDir(dir, entry, path)
		}
		if err != nil {
			dir.Close()
			return nil, 0, err
		}
		return dir, j + 1, nil
	}
	return nil, 0, openErr
}

// sameDir checks that dir, opened as name, is the directory entry.
func sameDir(dir *os.Root, entry os.FileInfo, name string) error {
	opened, err := dir.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(opened, entry) {
		return fmt.Errorf("%s: %w", name, ErrPathChanged)
	}
	return nil
}

// openChildFile creates or truncates the file name inside dir, refusing a
// symlink in its place.
func openChildFile(dir fileOpener, name string, perm os.FileMode) (*os.File, error) {
	// O_EXCL never follows a link, so a new file is created only where asked.
	f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err == nil || !errors.Is(err, os.ErrExist) {
		return f, err
	}
	// The name exists. Open it without truncating, confirm the handle is the
	// entry itself rather than a link target, and only then truncate.
	entry, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if entry.IsDir() {
		return nil, &os.PathError{Op: "create", Path: name, Err: syscall.EISDIR}
	}
	if !entry.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w", name, ErrPathChanged)
	}
	f, err = dir.OpenFile(name, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err == nil && !os.SameFile(opened, entry) {
		err = fmt.Errorf("%s: %w", name, ErrPathChanged)
	}
	if err == nil {
		err = f.Truncate(0)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
