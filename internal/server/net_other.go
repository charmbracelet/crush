//go:build !windows

package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"sync"

	"github.com/charmbracelet/crush/internal/peercred"
)

// geteuid is the uid a unix socket peer must run as; tests replace it.
var geteuid = os.Geteuid

// listen binds network and address, reporting whether a stale socket file
// was removed first; a unix listener only accepts our own user's connections.
func listen(network, address string) (net.Listener, bool, error) {
	// A Linux abstract socket has no file: the kernel refuses a second bind
	// of a live name and drops it when its listener exits.
	file := network == "unix" && address != "" && !isAbstractSocket(address)
	var ln net.Listener
	var removedStale bool
	var err error
	if file {
		ln, removedStale, err = listenSocketFile(address)
	} else {
		ln, err = net.Listen(network, address) //nolint:noctx
	}
	if err != nil {
		return nil, removedStale, err
	}
	ul, ok := ln.(*net.UnixListener)
	if !ok {
		return ln, removedStale, nil
	}
	ul.SetUnlinkOnClose(false)
	l := &unixListener{Listener: ul, path: address}
	if file {
		if fi, err := statSocket(address); err == nil {
			l.bound = fi
		}
	}
	return l, removedStale, nil
}

// listenSocketFile binds the socket file at address restricted to its owner,
// first removing a stale socket there, all under the socket lock. Crush
// creates the default socket's private directory first (see
// [prepareSocketDir]).
func listenSocketFile(address string) (*net.UnixListener, bool, error) {
	if err := prepareSocketDir(address); err != nil {
		return nil, false, err
	}
	release, err := lockSocket(context.Background(), address)
	if err != nil {
		return nil, false, err
	}
	defer release()

	var removedStale bool
	if _, err := os.Stat(address); err == nil {
		removed, err := removeStaleSocketLocked(address)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, false, err
		}
		removedStale = removed
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
	if err != nil {
		return nil, removedStale, err
	}
	if err := os.Chmod(address, 0o600); err != nil {
		ln.Close()
		return nil, removedStale, err
	}
	return ln, removedStale, nil
}

// unixListener rejects other users' connections and removes its socket file
// on Close only while the path still refers to the socket it bound, unlike
// Go's own unlink, which can remove a replacement server's socket.
type unixListener struct {
	net.Listener
	path       string
	bound      os.FileInfo
	unlinkOnce sync.Once
}

// Accept returns the next connection that passes [checkPeer].
func (l *unixListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if err := checkPeer(conn); err != nil {
			slog.Warn("Rejected unix connection", "address", l.path, "error", err)
			conn.Close()
			continue
		}
		return conn, nil
	}
}

// checkPeer fails unless conn's peer runs as [geteuid] or peer credentials are unsupported.
func checkPeer(conn net.Conn) error {
	uid, err := peercred.UID(conn)
	switch {
	case errors.Is(err, errors.ErrUnsupported):
		return nil
	case err != nil:
		return err
	case uid != geteuid():
		return fmt.Errorf("peer uid %d is not %d", uid, geteuid())
	}
	return nil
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
