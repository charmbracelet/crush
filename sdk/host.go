package sdk

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// maxUnixSocketPathLen is the portable limit for a Unix socket path: the
// macOS sun_path field is 104 bytes, Linux allows 108.
const maxUnixSocketPathLen = 104

// DefaultHost returns the address of the server the crush CLI uses for the
// current user: a named pipe on Windows and a Unix socket in the user's
// runtime directory elsewhere. It returns "" if the current user cannot be
// determined.
func DefaultHost() string {
	id := currentUserID()
	if id == "" {
		return ""
	}
	sock := fmt.Sprintf("crush-%s.sock", id)
	if runtime.GOOS == "windows" {
		return "npipe:////./pipe/" + sock
	}
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = os.TempDir()
	}
	path := filepath.Join(dir, sock)
	if len(path) > maxUnixSocketPathLen {
		path = filepath.Join("/tmp", sock)
	}
	return "unix://" + path
}

// parseHost splits a host such as "unix:///tmp/crush.sock",
// "npipe:////./pipe/crush.sock" or "http://127.0.0.1:8080" into the
// network to dial and the address on it. "http" is an alias for "tcp".
func parseHost(host string) (network, addr string, err error) {
	network, addr, ok := strings.Cut(host, "://")
	if !ok || addr == "" {
		return "", "", fmt.Errorf("crush: invalid host %q: want unix://, npipe://, tcp:// or http://", host)
	}
	switch network {
	case "http", "tcp":
		// A trailing slash or path is not part of a dial address.
		addr, _, _ = strings.Cut(addr, "/")
		return "tcp", addr, nil
	case "unix":
		// On Linux a leading '@' names an abstract socket, which has no path.
		if !filepath.IsAbs(addr) && !strings.HasPrefix(addr, "@") {
			if addr, err = filepath.Abs(addr); err != nil {
				return "", "", fmt.Errorf("crush: invalid unix socket path: %w", err)
			}
		}
		return network, addr, nil
	case "npipe":
		return network, addr, nil
	}
	return "", "", fmt.Errorf("crush: unsupported network %q in host %q", network, host)
}
