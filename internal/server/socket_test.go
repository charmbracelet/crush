//go:build !windows

package server

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/peercred"
	"github.com/stretchr/testify/require"
)

// fakeTimeoutErr is a minimal net.Error implementation whose Timeout()
// returns true. It is used to verify that IsStaleSocketErr never
// classifies a timeout as stale.
type fakeTimeoutErr struct{}

func (fakeTimeoutErr) Error() string   { return "fake timeout" }
func (fakeTimeoutErr) Timeout() bool   { return true }
func (fakeTimeoutErr) Temporary() bool { return true }

func TestIsStaleSocketErr(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "ECONNREFUSED", err: syscall.ECONNREFUSED, want: true},
		{
			name: "wrapped ECONNREFUSED",
			err:  fmt.Errorf("dial: %w", syscall.ECONNREFUSED),
			want: true,
		},
		{name: "fs.ErrNotExist", err: fs.ErrNotExist, want: true},
		{
			name: "wrapped fs.ErrNotExist",
			err:  fmt.Errorf("stat: %w", fs.ErrNotExist),
			want: true,
		},
		{name: "timeout net.Error", err: fakeTimeoutErr{}, want: false},
		{name: "generic error", err: errors.New("boom"), want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, IsStaleSocketErr(tc.err))
		})
	}
}

// TestDefaultHost_UIDWithoutUserEnv guards against users that user.Current
// cannot resolve (no $USER or $HOME) sharing one socket.
func TestDefaultHost_UIDWithoutUserEnv(t *testing.T) {
	t.Setenv("USER", "")
	t.Setenv("HOME", "")
	require.Equal(t, fmt.Sprintf("crush-%d.sock", os.Getuid()), filepath.Base(DefaultHost()))
}

// TestDefaultHost_IgnoresTMPDIRAndHOME guards against terminals that
// disagree about $TMPDIR or $HOME (an SSH login, tmux, sudo) each starting
// a server of their own, or root resolving a directory another user owns.
func TestDefaultHost_IgnoresTMPDIRAndHOME(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	first := DefaultHost()
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	require.Equal(t, first, DefaultHost())
	os.Unsetenv("TMPDIR") //nolint:errcheck
	require.Equal(t, first, DefaultHost())
	require.True(t, strings.HasPrefix(first, "unix://"), first)
}

func TestDefaultHost_Dir(t *testing.T) {
	// A short base keeps the socket path under maxUnixSocketPathLen.
	base := shortTempDir(t)
	name := fmt.Sprintf("crush-%d.sock", os.Getuid())

	t.Setenv("XDG_RUNTIME_DIR", base)
	path, create := defaultSocket()
	require.Equal(t, filepath.Join(base, name), path)
	require.False(t, create, "Crush does not own $XDG_RUNTIME_DIR")

	// A runtime dir others can read is not used, as the XDG spec says.
	require.NoError(t, os.Chmod(base, 0o755))
	path, _ = defaultSocket()
	require.NotEqual(t, filepath.Join(base, name), path)

	t.Setenv("XDG_RUNTIME_DIR", "relative")
	path, _ = defaultSocket()
	require.False(t, strings.HasPrefix(path, "relative"), path)
}

// TestDefaultHost_LongPathFallback guards that a runtime dir too long to
// hold a bindable socket is skipped.
func TestDefaultHost_LongPathFallback(t *testing.T) {
	long := filepath.Join(t.TempDir(), strings.Repeat("d", maxUnixSocketPathLen))
	require.NoError(t, os.Mkdir(long, 0o700))
	t.Setenv("XDG_RUNTIME_DIR", long)

	path, create := defaultSocket()
	uid := os.Getuid()
	want := fmt.Sprintf("/run/user/%d/crush-%d.sock", uid, uid)
	if create {
		want = fmt.Sprintf("/tmp/crush-%d/crush-%d.sock", uid, uid)
	}
	require.Equal(t, want, path)
	require.Equal(t, "unix://"+path, DefaultHost())
}

// shortTempDir returns a private temporary directory whose path is short
// enough to hold a socket. The one t.TempDir returns on macOS is not.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "crush-test-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	dir, err = filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	return dir
}

func TestEnsurePrivateDir_Creates(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "crush")
	require.NoError(t, ensurePrivateDir(dir))
	fi, err := os.Lstat(dir)
	require.NoError(t, err)
	require.True(t, fi.IsDir())
	require.Equal(t, os.FileMode(0o700), fi.Mode().Perm())
	// An existing private directory is fine.
	require.NoError(t, ensurePrivateDir(dir))
}

// TestEnsurePrivateDir_Refuses guards against binding the socket in a
// directory another user created first, or can read.
func TestEnsurePrivateDir_Refuses(t *testing.T) {
	t.Parallel()
	base := t.TempDir()

	open := filepath.Join(base, "open")
	require.NoError(t, os.Mkdir(open, 0o700))
	require.NoError(t, os.Chmod(open, 0o777))
	require.ErrorContains(t, ensurePrivateDir(open), "has mode 0777, not 0700")

	target := filepath.Join(base, "target")
	require.NoError(t, os.Mkdir(target, 0o700))
	link := filepath.Join(base, "link")
	require.NoError(t, os.Symlink(target, link))
	require.ErrorContains(t, ensurePrivateDir(link), "is not a directory")

	file := filepath.Join(base, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	require.ErrorContains(t, ensurePrivateDir(file), "is not a directory")

	// Another user's directory: pretend we run as someone else.
	fi, err := os.Lstat(target)
	require.NoError(t, err)
	err = checkPrivateDir(target, fi, os.Getuid()+1)
	require.ErrorContains(t, err, fmt.Sprintf("is owned by uid %d", os.Getuid()))
	require.NoError(t, checkPrivateDir(target, fi, os.Getuid()))
}

// staleSocketPath creates a deterministic stale unix socket file on
// disk: the socket node exists but no goroutine is accepting on it.
// It does so by binding a listener, disabling unlink-on-close, then
// closing the listener. The path is returned so the caller can probe
// it. A leftover file is best-effort removed via t.Cleanup.
func staleSocketPath(t *testing.T, path string) {
	t.Helper()
	ln, err := net.Listen("unix", path) //nolint:noctx
	require.NoError(t, err)
	ul, ok := ln.(*net.UnixListener)
	require.True(t, ok, "expected *net.UnixListener, got %T", ln)
	ul.SetUnlinkOnClose(false)
	require.NoError(t, ul.Close())

	// Verify it is actually stale: dialing should fail.
	conn, dialErr := net.DialTimeout("unix", path, 200*time.Millisecond) //nolint:noctx
	if dialErr == nil {
		conn.Close()
		t.Fatalf("expected stale socket at %q to refuse connections", path)
	}
	require.True(t, IsStaleSocketErr(dialErr),
		"expected stale-socket dial error, got %v", dialErr)

	t.Cleanup(func() {
		_ = os.Remove(path)
	})
}

func TestListen_RemovesStaleSocket(t *testing.T) {
	// t.TempDir() yields a path that may already be near the macOS
	// sun_path limit; use a short filename to stay well under it.
	dir := t.TempDir()
	path := filepath.Join(dir, "s.sock")

	staleSocketPath(t, path)

	// Confirm the stale node is present before we call listen.
	_, statErr := os.Stat(path)
	require.NoError(t, statErr, "stale socket file should exist on disk")

	ln, removedStale, err := listen("unix", path)
	require.NoError(t, err)
	require.NotNil(t, ln)
	require.True(t, removedStale, "listen should report removedStale=true")
	t.Cleanup(func() {
		_ = ln.Close()
	})
}

func TestListen_LiveSocketNotRemoved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.sock")

	ln1, err := net.Listen("unix", path) //nolint:noctx
	require.NoError(t, err)

	// Drain accepts so the listener stays alive and responsive without
	// blocking the test on a stray connection.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln1.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	t.Cleanup(func() {
		_ = ln1.Close()
		wg.Wait()
	})

	ln2, removedStale, err := listen("unix", path)
	if ln2 != nil {
		_ = ln2.Close()
	}
	require.Error(t, err, "listen on a live socket must fail")
	require.False(t, removedStale,
		"a live socket must never be removed (got removedStale=true)")

	// The live socket file must still be on disk and dialable.
	_, statErr := os.Stat(path)
	require.NoError(t, statErr, "live socket file should still exist")
	conn, dialErr := net.DialTimeout("unix", path, 200*time.Millisecond) //nolint:noctx
	require.NoError(t, dialErr, "live socket should still accept dials")
	_ = conn.Close()
}

// TestListen_RacingStaleRecovery guards against a listen call that found a
// stale socket removing the live one a concurrent call bound meanwhile.
func TestListen_RacingStaleRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	staleSocketPath(t, path)

	probed := make(chan struct{})
	secondDone := make(chan struct{})
	var calls atomic.Int32
	origDial := dialSocket
	dialSocket = func(network, address string) (net.Conn, error) {
		conn, err := origDial(network, address)
		if calls.Add(1) == 1 {
			// Stall the first caller between its probe and its removal.
			close(probed)
			select {
			case <-secondDone:
			case <-time.After(time.Second):
			}
		}
		return conn, err
	}
	t.Cleanup(func() { dialSocket = origDial })

	firstErr := make(chan error, 1)
	go func() {
		ln, _, err := listen("unix", path)
		if err == nil {
			t.Cleanup(func() { _ = ln.Close() })
		}
		firstErr <- err
	}()
	<-probed
	ln2, _, err2 := listen("unix", path)
	close(secondDone)
	if err2 == nil {
		t.Cleanup(func() { _ = ln2.Close() })
	}
	require.NoError(t, <-firstErr)
	require.ErrorIs(t, err2, syscall.EADDRINUSE)
}

// TestListen_RestrictsSocketToOwner guards against a socket other users can
// connect to. The umask is process-wide, so this test is not parallel.
func TestListen_RestrictsSocketToOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	oldUmask := syscall.Umask(0)
	ln, _, err := listen("unix", path)
	syscall.Umask(oldUmask)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// TestListen_CloseKeepsReplacement guards against an exiting server's
// listener unlinking the socket of the replacement bound on its path.
func TestListen_CloseKeepsReplacement(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "s.sock")
	old, _, err := listen("unix", path)
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))
	repl, _, err := listen("unix", path)
	require.NoError(t, err)

	require.NoError(t, old.Close())
	_, err = os.Stat(path)
	require.NoError(t, err, "closing the old listener removed the replacement's socket")
	require.NoError(t, repl.Close())
	_, err = os.Stat(path)
	require.ErrorIs(t, err, fs.ErrNotExist, "a listener must still remove its own socket")
}

func TestRemoveSocket_RemovesSocket(t *testing.T) {
	t.Parallel()
	path := filepath.Join(shortTempDir(t), "s.sock")
	staleSocketPath(t, path)

	require.NoError(t, removeSocket(path))
	_, err := os.Lstat(path)
	require.ErrorIs(t, err, fs.ErrNotExist)
}

// TestRemoveSocketIfSame_KeepsReplacement guards against removing a socket
// that replaced the one the caller saw.
func TestRemoveSocketIfSame_KeepsReplacement(t *testing.T) {
	t.Parallel()
	path := filepath.Join(shortTempDir(t), "s.sock")
	staleSocketPath(t, path)
	old, err := os.Lstat(path)
	require.NoError(t, err)
	// Keep the old socket on disk so its inode cannot be reused.
	require.NoError(t, os.Rename(path, path+".old"))
	staleSocketPath(t, path)

	require.NoError(t, removeSocketIfSame(path, old))
	repl, err := os.Lstat(path)
	require.NoError(t, err, "a replacement socket must not be removed")

	require.NoError(t, removeSocketIfSame(path, repl))
	_, err = os.Lstat(path)
	require.ErrorIs(t, err, fs.ErrNotExist)
}

// TestAwaitSocketGone_KeepsNonSocket guards against the force-removal
// deleting whatever file --host points at.
func TestAwaitSocketGone_KeepsNonSocket(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "crush.json")
	require.NoError(t, os.WriteFile(path, []byte("{}"), 0o600))

	require.NoError(t, AwaitSocketGone(t.Context(), path))
	got, err := os.ReadFile(path)
	require.NoError(t, err, "a regular file must never be removed")
	require.Equal(t, "{}", string(got))
}

// TestAwaitSocketGone_KeepsReplacement guards against the force-removal
// deleting the socket of a server another client bound meanwhile.
func TestAwaitSocketGone_KeepsReplacement(t *testing.T) {
	t.Parallel()
	path := filepath.Join(shortTempDir(t), "s.sock")
	staleSocketPath(t, path)

	done := make(chan error, 1)
	go func() { done <- AwaitSocketGone(t.Context(), path) }()
	time.Sleep(300 * time.Millisecond)
	// Keep the old socket on disk so its inode cannot be reused.
	require.NoError(t, os.Rename(path, path+".old"))
	staleSocketPath(t, path)

	require.NoError(t, <-done)
	fi, err := os.Lstat(path)
	require.NoError(t, err, "the replacement's socket was removed")
	require.Equal(t, fs.ModeSocket, fi.Mode().Type())
}

// TestAwaitSocketGone_RemovesLeftoverSocket checks that the socket of a
// server that never let go is still removed.
func TestAwaitSocketGone_RemovesLeftoverSocket(t *testing.T) {
	t.Parallel()
	path := filepath.Join(shortTempDir(t), "s.sock")
	staleSocketPath(t, path)

	require.NoError(t, AwaitSocketGone(t.Context(), path))
	_, err := os.Lstat(path)
	require.ErrorIs(t, err, fs.ErrNotExist)
}

// TestRemoveStaleSocket_KeepsNonSocket guards against the client deleting a
// regular file or a directory, which on Linux refuse dials like a stale socket.
func TestRemoveStaleSocket_KeepsNonSocket(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "crush.json")
	require.NoError(t, os.WriteFile(file, []byte("{}"), 0o600))
	empty := filepath.Join(dir, "empty")
	require.NoError(t, os.Mkdir(empty, 0o700))

	for _, path := range []string{file, empty} {
		removed, err := RemoveStaleSocket(t.Context(), path)
		require.ErrorIs(t, err, ErrNotSocket)
		require.False(t, removed)
		_, err = os.Lstat(path)
		require.NoError(t, err, "RemoveStaleSocket removed %s", path)
		_, err = os.Lstat(path + ".lock")
		require.ErrorIs(t, err, fs.ErrNotExist, "left a lock file next to %s", path)
	}
}

func TestRemoveStaleSocket_RemovesStale(t *testing.T) {
	t.Parallel()
	path := filepath.Join(shortTempDir(t), "s.sock")
	staleSocketPath(t, path)

	removed, err := RemoveStaleSocket(t.Context(), path)
	require.NoError(t, err)
	require.True(t, removed)
	_, err = os.Lstat(path)
	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestRemoveStaleSocket_KeepsLiveSocket(t *testing.T) {
	t.Parallel()
	path := filepath.Join(shortTempDir(t), "s.sock")
	ln, err := net.Listen("unix", path) //nolint:noctx
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	removed, err := RemoveStaleSocket(t.Context(), path)
	require.NoError(t, err)
	require.False(t, removed)
	_, err = os.Lstat(path)
	require.NoError(t, err)
}

// TestListen_KeepsNonSocket guards against listen deleting a regular file
// or a directory at the socket path. On Linux both refuse connections the
// way a stale socket does.
func TestListen_KeepsNonSocket(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "crush.json")
	require.NoError(t, os.WriteFile(file, []byte("{}"), 0o600))
	empty := filepath.Join(dir, "empty")
	require.NoError(t, os.Mkdir(empty, 0o700))

	for _, path := range []string{file, empty} {
		ln, removedStale, err := listen("unix", path)
		if ln != nil {
			_ = ln.Close()
		}
		require.Error(t, err, "listen must fail on %s", path)
		require.False(t, removedStale)
		_, err = os.Lstat(path)
		require.NoError(t, err, "listen removed %s", path)
	}
}

func TestCheckPeer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", path) //nolint:noctx
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	conn, err := net.Dial("unix", path) //nolint:noctx
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, checkPeer(conn), "same user")
	if _, err := peercred.UID(conn); errors.Is(err, errors.ErrUnsupported) {
		t.Skip("no peer credentials on", runtime.GOOS)
	}
	euid := os.Geteuid()
	t.Cleanup(func() { geteuid = os.Geteuid })
	geteuid = func() int { return euid + 1 }
	require.ErrorContains(t, checkPeer(conn), fmt.Sprintf("peer uid %d is not %d", euid, euid+1))
}

// TestListen_RejectsOtherUser guards against a unix listener serving
// another user, who can reach a Linux abstract socket whatever its
// permissions. The listener is told it runs as another uid instead, so the
// test swaps a package variable and is not parallel.
func TestListen_RejectsOtherUser(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	ln, _, err := listen("unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	probe, err := net.Dial("unix", path) //nolint:noctx
	require.NoError(t, err)
	t.Cleanup(func() { _ = probe.Close() })
	if _, err := peercred.UID(probe); errors.Is(err, errors.ErrUnsupported) {
		t.Skip("no peer credentials on", runtime.GOOS)
	}

	// The probe is ours, so it is accepted.
	c, err := ln.Accept()
	require.NoError(t, err)
	_ = c.Close()

	euid := os.Geteuid()
	t.Cleanup(func() { geteuid = os.Geteuid })
	geteuid = func() int { return euid + 1 }
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			accepted <- c
		}
		close(accepted)
	}()

	conn, err := net.Dial("unix", path) //nolint:noctx
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err = conn.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF, "the connection should have been closed")

	require.NoError(t, ln.Close())
	_, ok := <-accepted
	require.False(t, ok, "Accept returned another user's connection")
}

// TestListen_AbstractSocket guards against an abstract socket leaving a
// lock file in the current directory, or being treated as a file at all.
func TestListen_AbstractSocket(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("abstract sockets are Linux only")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	name := fmt.Sprintf("@crush-test-%d-%d", os.Getpid(), time.Now().UnixNano())

	ln, _, err := listen("unix", name)
	require.NoError(t, err)
	_, _, err = listen("unix", name)
	require.ErrorIs(t, err, syscall.EADDRINUSE)

	conn, err := net.Dial("unix", name) //nolint:noctx
	require.NoError(t, err)
	_ = conn.Close()
	require.NoError(t, ln.Close())

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries, "listen created files in the current directory")
}
