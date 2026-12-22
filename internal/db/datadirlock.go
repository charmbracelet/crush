package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/lock"
	"github.com/charmbracelet/crush/internal/version"
)

// ErrDataDirLocked is returned by Connect when the data directory is
// already in use by another crush process.
var ErrDataDirLocked = errors.New("data directory already in use by another crush process")

// dataDirLockFile is the name of the lock file inside the data
// directory. It lives next to crush.db so users can `ls` and find it.
const dataDirLockFile = "crush.lock"

// DataDirOwner is what the holder of a data-dir lock records about itself in the lock file.
type DataDirOwner struct {
	PID       int    `json:"pid"`
	Version   string `json:"version,omitempty"`
	StartedAt string `json:"started_at,omitempty"`
	// Server is the holding Crush server's address, empty when the holder is not a server.
	Server string `json:"server,omitempty"`
}

// DataDirLockedError is the [ErrDataDirLocked] a contender gets, with what the holder recorded.
type DataDirLockedError struct {
	Dir   string
	Owner DataDirOwner
}

func (e *DataDirLockedError) Error() string {
	msg := fmt.Sprintf("%s: %s", ErrDataDirLocked, e.Dir)
	if e.Owner.PID == 0 {
		return msg
	}
	parts := []string{fmt.Sprintf("pid=%d", e.Owner.PID)}
	if e.Owner.StartedAt != "" {
		parts = append(parts, "version="+e.Owner.Version, "started_at="+e.Owner.StartedAt)
	}
	if e.Owner.Server != "" {
		parts = append(parts, "server="+e.Owner.Server)
	}
	return msg + " (owner " + strings.Join(parts, " ") + ")"
}

func (e *DataDirLockedError) Unwrap() error { return ErrDataDirLocked }

// Hint tells the user which process holds the lock and, for a server, how to reach it.
func (e *DataDirLockedError) Hint() string {
	if e.Owner.Server == "" {
		return fmt.Sprintf("this project is open in another Crush process (pid %d)", e.Owner.PID)
	}
	return fmt.Sprintf("this project is open in another Crush process (pid %d, server %s); pass --host %s to use it",
		e.Owner.PID, e.Owner.Server, e.Owner.Server)
}

// dataDirLock represents an acquired exclusive lock on a data
// directory. release closes the underlying file descriptor which the
// kernel uses to drop the OS-level lock.
type dataDirLock struct {
	release func()
}

// acquireDataDirLock takes an exclusive non-blocking lock on
// {dataDir}/crush.lock. If the lock is already held by another
// process, it returns ErrDataDirLocked wrapped with a diagnostic that
// includes whatever owner info that process wrote. server is the caller's server address, or empty.
//
// Acquisition is skipped (returning a no-op lock) when
// CRUSH_SKIP_DATADIR_LOCK is set to a truthy value. This is intended
// as an escape hatch for hostile filesystems that do not implement
// advisory locking; it should not be used in normal operation.
func acquireDataDirLock(dataDir, server string) (*dataDirLock, error) {
	if skipDataDirLock() {
		return &dataDirLock{release: func() {}}, nil
	}

	path := filepath.Join(dataDir, dataDirLockFile)
	release, err := lock.TryFile(path)
	if err != nil {
		if errors.Is(err, lock.ErrContended) {
			return nil, contendedLockError(dataDir, path)
		}
		return nil, fmt.Errorf("failed to lock data directory %q: %w", dataDir, err)
	}

	// Record ownership metadata so a contending process can identify
	// us. Failures here are non-fatal: the OS-level lock is what
	// actually guarantees mutual exclusion, and a missing/partial JSON
	// payload only degrades the diagnostic a contender prints.
	if err := writeOwnerInfo(path, server); err != nil {
		slog.Debug("Failed to write data-dir owner info", "path", path, "error", err)
	}

	// The lock file itself is intentionally never unlinked. flock is
	// keyed by inode, not by path, and any close-then-unlink (or
	// unlink-then-close) ordering opens a window where two processes
	// can each hold a flock on a different inode that lives at the
	// same path. Leaving the file in place lets every acquirer see
	// the same inode and lets the kernel arbitrate correctly.
	return &dataDirLock{release: release}, nil
}

// skipDataDirLock reports whether the data-dir lock should be bypassed.
func skipDataDirLock() bool {
	v, _ := strconv.ParseBool(os.Getenv("CRUSH_SKIP_DATADIR_LOCK"))
	return v
}

// writeOwnerInfo truncates and rewrites the lock file with the current
// process's identifying information. It is called only after the lock
// is held.
func writeOwnerInfo(path, server string) error {
	info := DataDirOwner{
		PID:       os.Getpid(),
		Version:   version.Version,
		StartedAt: time.Now().UTC().Format(time.RFC3339),
		Server:    server,
	}
	payload, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	return os.WriteFile(path, payload, 0o600)
}

// readOwnerInfo returns the lock file's recorded owner, if it parses.
// A missing or malformed file yields an empty struct and no error;
// the caller decides what to surface to the user.
func readOwnerInfo(path string) DataDirOwner {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return DataDirOwner{}
	}
	var info DataDirOwner
	_ = json.Unmarshal(raw, &info)
	return info
}

// contendedLockError builds a [DataDirLockedError] from the owner info in the lock file.
func contendedLockError(dataDir, lockPath string) error {
	return &DataDirLockedError{Dir: dataDir, Owner: readOwnerInfo(lockPath)}
}
