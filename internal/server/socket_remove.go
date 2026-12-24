package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"time"

	"github.com/charmbracelet/crush/internal/lock"
)

// socketLockTimeout bounds the wait for another process holding the lock
// on the same Unix socket path, normally for one probe and one bind.
const socketLockTimeout = 5 * time.Second

// staleSocketDialTimeout bounds the probe used to detect whether a Unix
// socket file on disk is backed by a live listener.
const staleSocketDialTimeout = 200 * time.Millisecond

// dialSocket probes the socket file at address for a live listener; a
// variable so tests can stall a caller between its probe and its removal.
var dialSocket = func(network, address string) (net.Conn, error) {
	return net.DialTimeout(network, address, staleSocketDialTimeout)
}

// ErrNotSocket reports that a path expected to hold a Unix socket holds
// something else, such as a regular file or a directory.
var ErrNotSocket = errors.New("not a socket")

// statSocket is os.Lstat that fails with ErrNotSocket for anything but a socket.
func statSocket(path string) (os.FileInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode().Type() != fs.ModeSocket {
		return nil, fmt.Errorf("%s exists and is %w", path, ErrNotSocket)
	}
	return fi, nil
}

// removeSocket removes the Unix socket at path, refusing anything else, since
// on Linux a file or directory refuses dials just like a stale socket.
func removeSocket(path string) error {
	if _, err := statSocket(path); err != nil {
		return err
	}
	return os.Remove(path)
}

// removeSocketIfSame removes the Unix socket at path only while it is still bound.
func removeSocketIfSame(path string, bound os.FileInfo) error {
	fi, err := statSocket(path)
	if err != nil {
		return err
	}
	if !os.SameFile(fi, bound) {
		return nil
	}
	return os.Remove(path)
}

// lockSocket takes the lock on address+".lock" (never removed: it is keyed by
// inode) that serializes probing, removing and binding the socket at address.
func lockSocket(ctx context.Context, address string) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, socketLockTimeout)
	defer cancel()
	release, err := lock.File(ctx, address+".lock")
	if err != nil {
		return nil, fmt.Errorf("lock socket path: %w", err)
	}
	return release, nil
}

// removeStaleSocketLocked removes the socket at path if nothing listens on it;
// the caller holds lockSocket. Errors from removeSocket are returned as is.
func removeStaleSocketLocked(path string) (bool, error) {
	conn, err := dialSocket("unix", path)
	if err == nil {
		conn.Close()
		return false, nil
	}
	if !IsStaleSocketErr(err) {
		return false, nil
	}
	if err := removeSocket(path); err != nil {
		return false, err
	}
	return true, nil
}

// RemoveStaleSocket removes the Unix socket at path if nothing listens on it
// and reports whether path is now free; anything but a socket is an error.
func RemoveStaleSocket(ctx context.Context, path string) (removed bool, err error) {
	// Checked before locking, so no lock file is left next to a non-socket.
	if _, err := statSocket(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		return false, err
	}
	release, err := lockSocket(ctx, path)
	if err != nil {
		return false, err
	}
	defer release()
	removed, err = removeStaleSocketLocked(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return true, nil
	case err != nil:
		return false, fmt.Errorf("failed to remove stale server socket %q: %w", path, err)
	case removed:
		slog.Warn("Removed stale server socket", "path", path)
	}
	return removed, nil
}

// AwaitSocketGone waits briefly for the socket at path to go, then removes it
// under lockSocket only if it is still the socket found on entry.
func AwaitSocketGone(ctx context.Context, path string) error {
	bound, _ := statSocket(path)
	for range 20 {
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if bound == nil {
		return nil
	}
	release, err := lockSocket(ctx, path)
	if err != nil {
		slog.Warn("Failed to lock server socket, leaving it in place", "path", path, "error", err)
		return nil
	}
	defer release()
	if err := removeSocketIfSame(path, bound); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("Failed to remove server socket", "path", path, "error", err)
	}
	return nil
}
