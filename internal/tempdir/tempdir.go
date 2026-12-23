// Package tempdir makes temporary directories that a killed process leaves
// behind only until the next one starts, and that a running one gets back
// when something cleans the temp folder.
package tempdir

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/lock"
)

// lockName is the file each directory's owner keeps locked while it runs.
const lockName = ".owner.lock"

// held keeps each lock's file open; the garbage collector would close it.
var (
	heldMu sync.Mutex
	held   = map[string]func(){}
)

// Make creates a directory like os.MkdirTemp("", prefix+"*") and keeps it
// locked until remove runs or the process exits. It first removes the
// directories under prefix whose owner has exited without cleaning up.
func Make(prefix string) (dir string, remove func(), err error) {
	sweep(prefix, time.Now())

	dir, err = os.MkdirTemp("", prefix+"*")
	if err != nil {
		return "", nil, err
	}
	if err := own(dir); err != nil {
		return "", nil, err
	}
	return dir, sync.OnceFunc(func() { drop(dir) }), nil
}

// own locks dir, which this process has just made, until drop runs.
func own(dir string) error {
	release, err := lock.TryFile(filepath.Join(dir, lockName))
	if err != nil {
		_ = os.RemoveAll(dir)
		return err
	}

	heldMu.Lock()
	held[dir] = release
	heldMu.Unlock()
	return nil
}

// drop unlocks and removes dir.
func drop(dir string) {
	heldMu.Lock()
	release := held[dir]
	delete(held, dir)
	heldMu.Unlock()
	if release != nil {
		release()
	}
	_ = os.RemoveAll(dir)
}

// Dir is a directory made by Keep.
type Dir struct {
	// path never changes, so a command that was given it before the
	// directory was made again can still use it.
	path string

	mu    sync.Mutex
	fill  func(dir string) (stop func(), err error)
	stop  func()
	files []os.FileInfo
}

// Keep makes a directory like Make and has fill put files in it. The stop
// that fill returns runs before the files are removed or made again. Systems
// clean their temp folder while Crush runs, so call Restore before each use.
func Keep(prefix string, fill func(dir string) (stop func(), err error)) (*Dir, error) {
	path, _, err := Make(prefix)
	if err != nil {
		return nil, err
	}
	d := &Dir{path: path, fill: fill}
	if err := d.refill(); err != nil {
		d.Remove()
		return nil, err
	}
	return d, nil
}

// Restore makes the directory and its files again if any of them is gone. It
// does nothing after Remove. Nil-safe.
func (d *Dir) Restore() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fill == nil || d.intact() {
		return nil
	}
	d.clear()
	// Mkdir fails if another user has taken the path, so that no command
	// runs that user's files.
	if err := os.Mkdir(d.path, 0o700); err != nil {
		return err
	}
	if err := own(d.path); err != nil {
		return err
	}
	return d.refill()
}

// Remove removes the directory for good.
func (d *Dir) Remove() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fill = nil
	d.clear()
}

func (d *Dir) clear() {
	if d.stop != nil {
		d.stop()
	}
	d.stop, d.files = nil, nil
	drop(d.path)
}

// refill runs fill and notes which files there are then, the lock included.
func (d *Dir) refill() error {
	stop, err := d.fill(d.path)
	if err != nil {
		return err
	}
	d.stop = stop
	entries, err := os.ReadDir(d.path)
	if err != nil {
		return err
	}
	files := make([]os.FileInfo, len(entries))
	for i, e := range entries {
		if files[i], err = e.Info(); err != nil {
			return err
		}
	}
	d.files = files
	return nil
}

// intact reports whether every file is still the one that refill noted. A
// name alone proves nothing: in a shared temp folder, any user can take the
// path of a directory that is gone. The lock file's identity cannot be
// taken, since it stays in use while the file is open.
func (d *Dir) intact() bool {
	for _, noted := range d.files {
		info, err := os.Lstat(filepath.Join(d.path, noted.Name()))
		if err != nil || !os.SameFile(info, noted) {
			return false
		}
	}
	return d.files != nil
}

// minAge keeps a sweep off a directory whose owner has not locked it yet.
const minAge = time.Minute

// sweep removes prefix's directories whose lock no process holds. Ones
// without a lock file were not made by Make and are left alone.
func sweep(prefix string, now time.Time) {
	tmp := os.TempDir()
	entries, err := os.ReadDir(tmp)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		dir := filepath.Join(tmp, e.Name())
		lockPath := filepath.Join(dir, lockName)
		info, err := os.Stat(lockPath)
		if err != nil || now.Sub(info.ModTime()) < minAge {
			continue
		}
		release, err := lock.TryFile(lockPath)
		if err != nil {
			continue
		}
		// Release first: Windows cannot delete a file that is still open.
		release()
		_ = os.RemoveAll(dir)
	}
}
