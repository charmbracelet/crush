//go:build !windows

package server

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"strings"
	"sync"
)

// listen binds network/address; for unix it first removes a stale socket
// file under lockSocket (see removeStaleSocketLocked) and reports whether it did.
func listen(network, address string) (net.Listener, bool, error) {
	var removedStale bool
	if network == "unix" && address != "" {
		release, err := lockSocket(context.Background(), address)
		if err != nil {
			return nil, false, err
		}
		defer release()

		if _, err := os.Stat(address); err == nil {
			removed, err := removeStaleSocketLocked(address)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, false, err
			}
			removedStale = removed
		}
	}
	//nolint:noctx
	ln, err := net.Listen(network, address)
	if err != nil {
		return nil, removedStale, err
	}
	// The socket is created with the process umask, which may let other
	// users connect when it lives in a shared directory such as /tmp.
	// Restrict it to its owner. Linux abstract sockets (a leading '@')
	// have no file to chmod.
	if network == "unix" && !strings.HasPrefix(address, "@") {
		if err := os.Chmod(address, 0o600); err != nil {
			ln.Close()
			return nil, removedStale, err
		}
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
		l := &unixListener{Listener: ul, path: address}
		if fi, err := statSocket(address); err == nil {
			l.bound = fi
		}
		return l, removedStale, nil
	}
	return ln, removedStale, nil
}

// unixListener removes its socket file on Close only while the path
// still refers to the socket it bound. Go's own unlink on close removes
// whatever is at the path by then, which can be a replacement server's
// socket: a client that gives up waiting for this server to exit removes
// the path and starts a new server on it.
type unixListener struct {
	net.Listener
	path       string
	bound      os.FileInfo
	unlinkOnce sync.Once
}

// Close removes the socket file if it is still the one this listener
// bound, then closes the listener. The check runs once, while the socket
// is still open, so its inode cannot have been reused by another file.
func (l *unixListener) Close() error {
	l.unlinkOnce.Do(func() {
		if l.bound != nil {
			_ = removeSocketIfSame(l.path, l.bound)
		}
	})
	return l.Listener.Close()
}
