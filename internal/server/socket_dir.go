//go:build !windows

package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// DefaultHost returns the default server host, the socket crush-<uid>.sock in a per-user directory that ignores $TMPDIR.
func DefaultHost() string {
	path, _ := defaultSocket()
	return "unix://" + path
}

// defaultSocket returns the default socket path and whether Crush must create its directory.
func defaultSocket() (path string, create bool) {
	uid := os.Getuid()
	name := fmt.Sprintf("crush-%d.sock", uid)
	for _, dir := range []string{os.Getenv("XDG_RUNTIME_DIR"), fmt.Sprintf("/run/user/%d", uid)} {
		if path := filepath.Join(dir, name); usableRuntimeDir(dir, uid) && len(path) <= maxUnixSocketPathLen {
			return path, false
		}
	}
	return filepath.Join("/tmp", fmt.Sprintf("crush-%d", uid), name), true
}

// usableRuntimeDir reports whether dir is an absolute path to a directory owned by uid with mode 0700, as XDG requires.
func usableRuntimeDir(dir string, uid int) bool {
	if dir == "" || !filepath.IsAbs(dir) {
		return false
	}
	fi, err := os.Stat(dir)
	return err == nil && checkPrivateDir(dir, fi, uid) == nil
}

// prepareSocketDir creates the default socket's directory when address is the default socket and Crush owns its directory.
func prepareSocketDir(address string) error {
	if path, create := defaultSocket(); create && address == path {
		return ensurePrivateDir(filepath.Dir(path))
	}
	return nil
}

// ensurePrivateDir creates dir with mode 0700 if missing, then refuses it unless it is a real directory we own with mode 0700.
func ensurePrivateDir(dir string) error {
	switch err := os.Mkdir(dir, 0o700); {
	case err == nil:
		// The umask may have taken away bits the owner needs.
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("failed to create socket directory: %w", err)
		}
	case !errors.Is(err, fs.ErrExist):
		return fmt.Errorf("failed to create socket directory: %w", err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("failed to check socket directory: %w", err)
	}
	return checkPrivateDir(dir, fi, os.Getuid())
}

// checkPrivateDir returns an error unless fi, describing dir, is a directory owned by uid with mode 0700.
func checkPrivateDir(dir string, fi fs.FileInfo, uid int) error {
	const hint = "remove it or pass --host"
	if !fi.IsDir() {
		return fmt.Errorf("socket directory %s is not a directory; %s", dir, hint)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("socket directory %s: unknown owner; %s", dir, hint)
	}
	if int(st.Uid) != uid {
		return fmt.Errorf("socket directory %s is owned by uid %d, not %d; %s",
			dir, st.Uid, uid, hint)
	}
	if perm := fi.Mode().Perm(); perm != 0o700 {
		return fmt.Errorf("socket directory %s has mode %#o, not 0700; %s",
			dir, perm, hint)
	}
	return nil
}
