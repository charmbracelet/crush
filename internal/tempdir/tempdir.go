// Package tempdir makes temporary directories that a killed process leaves
// behind only until the next one starts.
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
	release, err := lock.TryFile(filepath.Join(dir, lockName))
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}

	heldMu.Lock()
	held[dir] = release
	heldMu.Unlock()

	var once sync.Once
	return dir, func() {
		once.Do(func() {
			heldMu.Lock()
			delete(held, dir)
			heldMu.Unlock()
			release()
			_ = os.RemoveAll(dir)
		})
	}, nil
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
