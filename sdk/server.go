package sdk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

// ServerOptions configures a server started by [StartServer].
type ServerOptions struct {
	// Binary is the crush executable to run. Empty means "crush" from
	// PATH. Use the Crush release matching this SDK's version.
	Binary string
	// Host is the address to serve on, in the form [Connect] accepts.
	// Empty means a private Unix socket, or named pipe on Windows, that
	// only this process knows.
	Host string
	// DataDir is the server's global data directory. Empty means the
	// crush default.
	DataDir string
	// Env is added to the server's environment, such as API keys for
	// providers. The server inherits this process's environment as well.
	Env []string
	// Stderr receives the server's error output. Nil discards it.
	Stderr io.Writer
	// StartTimeout bounds how long the server may take to come up.
	// Zero means 30 seconds.
	StartTimeout time.Duration
	// IdleTimeout is how long the server keeps running while it hosts no
	// workspace, whether because none is open yet or the last one closed,
	// in whole seconds. Zero means crush's default, a minute.
	IdleTimeout time.Duration
}

// embeddedServer is a server process a [Client] owns.
type embeddedServer struct {
	cmd    *exec.Cmd
	exited chan struct{} // Closed once the process has exited.
	tmpDir string        // Holds the private socket, if any.
}

// StartServer runs a Crush server from the crush binary and connects to
// it. [Client.Close] stops the server again.
//
// The server stops on its own once it has hosted no workspace for
// [ServerOptions.IdleTimeout], so it does not outlive this process even if
// Close never runs. Open a workspace within that time, and keep one open
// for as long as the Client is in use.
func StartServer(ctx context.Context, opts ServerOptions) (*Client, error) {
	bin := opts.Binary
	if bin == "" {
		bin = "crush"
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		return nil, fmt.Errorf("crush: crush binary not found; install it or set ServerOptions.Binary: %w", err)
	}

	srv := &embeddedServer{exited: make(chan struct{})}
	host := opts.Host
	if host == "" {
		if host, srv.tmpDir, err = privateHost(); err != nil {
			return nil, err
		}
	}
	c, err := newClient(host)
	if err != nil {
		srv.cleanup()
		return nil, err
	}
	if opts.Host != "" {
		// Another server answering there would get this Client's requests,
		// with their prompts and environment, instead of the one started here.
		probe, cancel := context.WithTimeout(ctx, time.Second)
		err := c.Health(probe)
		cancel()
		if err == nil {
			return nil, fmt.Errorf("crush: a server is already running at %s; use Connect to use it", host)
		}
	}

	args := []string{"server", "--host", host}
	if opts.DataDir != "" {
		args = append(args, "--data-dir", opts.DataDir)
	}
	// The server outlives ctx, which only bounds starting it.
	srv.cmd = exec.Command(path, args...) //nolint:noctx
	// A spawned server stops on its own once idle, and closes workspaces
	// whose clients are gone, like the one the crush CLI starts.
	srv.cmd.Env = append(append(os.Environ(), opts.Env...), "CRUSH_SPAWNED_SERVER=1")
	if opts.IdleTimeout > 0 {
		secs := max(int(opts.IdleTimeout/time.Second), 1)
		srv.cmd.Env = append(srv.cmd.Env, "CRUSH_SERVER_IDLE_TIMEOUT="+strconv.Itoa(secs))
	}
	srv.cmd.Stderr = opts.Stderr
	hideWindow(srv.cmd)
	if err := srv.cmd.Start(); err != nil {
		srv.cleanup()
		return nil, fmt.Errorf("crush: start server: %w", err)
	}
	go func() {
		_ = srv.cmd.Wait()
		close(srv.exited)
	}()

	timeout := opts.StartTimeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	if err := srv.waitHealthy(ctx, c, timeout); err != nil {
		srv.kill()
		srv.cleanup()
		return nil, err
	}
	c.server = srv
	return c, nil
}

// privateHost returns an address no other process knows to serve on, and
// the directory to remove afterwards, if any.
func privateHost() (host, dir string, err error) {
	if runtime.GOOS == "windows" {
		return "npipe:////./pipe/crush-sdk-" + newID() + ".sock", "", nil
	}
	dir, err = os.MkdirTemp("", "crush-sdk-")
	if err != nil {
		return "", "", fmt.Errorf("crush: create socket directory: %w", err)
	}
	sock := filepath.Join(dir, "crush.sock")
	if len(sock) > maxUnixSocketPathLen {
		// macOS temporary directories can be too deep for a socket.
		_ = os.Remove(dir)
		if dir, err = os.MkdirTemp("/tmp", "crush-sdk-"); err != nil {
			return "", "", fmt.Errorf("crush: create socket directory: %w", err)
		}
		sock = filepath.Join(dir, "crush.sock")
	}
	return "unix://" + sock, dir, nil
}

// waitHealthy polls the server until it answers, it exits, or timeout or
// ctx ends.
func (s *embeddedServer) waitHealthy(ctx context.Context, c *Client, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		err := c.Health(ctx)
		if err == nil {
			return nil
		}
		select {
		case <-s.exited:
			return fmt.Errorf("crush: server exited before it was ready: %s", s.cmd.ProcessState)
		case <-ctx.Done():
			return fmt.Errorf("crush: server did not become ready: %w", errors.Join(ctx.Err(), err))
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// stop shuts the server down gracefully, killing it if it has not gone
// once ctx ends. The Client has already closed its workspaces.
func (s *embeddedServer) stop(ctx context.Context, c *Client) error {
	defer s.cleanup()
	askToStop(ctx, c, s)
	select {
	case <-s.exited:
		return nil
	case <-ctx.Done():
		s.kill()
		return fmt.Errorf("crush: server did not shut down in time and was killed")
	}
}

func (s *embeddedServer) kill() {
	_ = s.cmd.Process.Kill()
	<-s.exited
}

func (s *embeddedServer) cleanup() {
	if s.tmpDir != "" {
		_ = os.RemoveAll(s.tmpDir)
	}
}
