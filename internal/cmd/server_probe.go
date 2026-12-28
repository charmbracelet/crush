package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/peercred"
	"github.com/charmbracelet/crush/internal/server"
)

// dialProbeTimeout bounds the dials that check whether a server endpoint is live; a busy pipe is retried until then.
const dialProbeTimeout = 200 * time.Millisecond

// dialServer connects to the server at hostURL, giving up after dialProbeTimeout.
func dialServer(ctx context.Context, hostURL *url.URL) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialProbeTimeout)
	defer cancel()
	c, err := client.NewClient("", hostURL.Scheme, hostURL.Host)
	if err != nil {
		return nil, err
	}
	return c.Dial(ctx, hostURL.Scheme, hostURL.Host)
}

// probePipe connects to the named pipe at addr and hangs up again. It is a
// variable so tests can simulate the states of a pipe on any platform.
var probePipe = func(ctx context.Context, addr string) error {
	conn, err := dialServer(ctx, &url.URL{Scheme: "npipe", Host: addr})
	if err != nil {
		return err
	}
	conn.Close()
	return nil
}

// statServerEndpoint reports whether the server's endpoint exists the way
// os.Stat does: nil if it does, an error matching fs.ErrNotExist if it does
// not, and any other error if that cannot be told.
//
// A named pipe is not a file. Stat'ing or removing one opens it as a
// client, which fails with ERROR_PIPE_BUSY whenever no instance is
// listening, e.g. between two accepts or while an exiting server drains
// its connections. So a pipe is dialed instead, and anything but "not
// found" means a server still holds the name.
func statServerEndpoint(ctx context.Context, hostURL *url.URL) error {
	if hostURL.Scheme != "npipe" {
		_, err := os.Stat(hostURL.Host)
		return err
	}
	if err := probePipe(ctx, hostURL.Host); errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// errServerNotResponding is a server that accepts connections but never answers, e.g. stopped (SIGSTOP) or deadlocked.
type errServerNotResponding struct {
	host string
	pid  int
}

func (e errServerNotResponding) Error() string {
	if e.pid > 0 {
		return fmt.Sprintf("the Crush server at %s is not responding (pid %d); resume it (kill -CONT %d) or stop it (kill %d) and try again",
			e.host, e.pid, e.pid, e.pid)
	}
	return fmt.Sprintf("the Crush server at %s is not responding; resume or stop that crush server process and try again", e.host)
}

// checkWedged returns [errServerNotResponding] if err timed out while hostURL still accepts connections, else nil.
func checkWedged(ctx context.Context, hostURL *url.URL, err error) error {
	if !isTimeout(err) || ctx.Err() != nil {
		return nil
	}
	conn, err := dialServer(ctx, hostURL)
	if err != nil {
		return nil
	}
	defer conn.Close()
	pid, _ := peercred.PID(conn)
	return errServerNotResponding{host: hostURL.Host, pid: pid}
}

// isTimeout reports whether err is a request running out of time, as
// opposed to finding no server.
func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// serverRunning reports whether a server is already answering on the configured host, without spawning one; it fails for a wedged server.
func serverRunning(ctx context.Context) (bool, error) {
	hostURL, err := server.ParseHostURL(clientHost)
	if err != nil {
		return false, nil
	}
	err = probeHealthWithin(ctx, hostURL, 500*time.Millisecond)
	if isTimeout(err) && ctx.Err() == nil {
		// A busy server may just be slow; give it as long as a version check before calling it wedged.
		err = probeHealthWithin(ctx, hostURL, versionCheckTimeout)
	}
	if err == nil {
		return true, nil
	}
	return false, checkWedged(ctx, hostURL, err)
}

// useRunningServer reports whether a one-off command should attach to a server that is already up rather than run locally.
func useRunningServer(ctx context.Context, clientServer bool) (bool, error) {
	if !clientServer {
		return false, nil
	}
	return serverRunning(ctx)
}

// probeHealthWithin is [quickHealthProbe] bounded by timeout.
func probeHealthWithin(ctx context.Context, hostURL *url.URL, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return quickHealthProbe(ctx, hostURL)
}

// quickHealthProbe issues a single readiness request with the caller's
// context and returns nil iff the server is responsive right now.
func quickHealthProbe(ctx context.Context, hostURL *url.URL) error {
	httpClient, reqURL, err := readinessHTTPClient(hostURL)
	if err != nil {
		return err
	}
	return probeHealth(ctx, httpClient, reqURL, hostURL)
}

// readinessHTTPClient builds an *http.Client whose transport dials the
// server using the same scheme-aware logic as *client.Client (unix
// socket, named pipe, or tcp).
func readinessHTTPClient(hostURL *url.URL) (*http.Client, string, error) {
	c, err := client.NewClient("", hostURL.Scheme, hostURL.Host)
	if err != nil {
		return nil, "", err
	}

	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return c.Dial(ctx, network, addr)
	}
	if hostURL.Scheme == "unix" || hostURL.Scheme == "npipe" {
		tr.DisableCompression = true
	}

	httpClient := &http.Client{Transport: tr}

	// For unix sockets / named pipes we still need a syntactically valid
	// HTTP URL; the actual address is resolved by the dialer.
	host := hostURL.Host
	if hostURL.Scheme == "unix" || hostURL.Scheme == "npipe" {
		host = client.DummyHost
	}
	reqURL := (&url.URL{Scheme: "http", Host: host, Path: "/v1/health"}).String()
	return httpClient, reqURL, nil
}

// probeHealth issues a single GET to the readiness endpoint and treats
// any 2xx response as success. A server that is shutting down answers
// 503, reported as an error wrapping [client.ErrServerShuttingDown].
func probeHealth(ctx context.Context, h *http.Client, reqURL string, hostURL *url.URL) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return err
	}
	if hostURL.Scheme == "unix" || hostURL.Scheme == "npipe" {
		req.Host = client.DummyHost
	} else if token := serverToken(); token != "" {
		// Health needs no token, but reaching the server by name can.
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rsp, err := h.Do(req)
	if err != nil {
		return err
	}
	defer rsp.Body.Close()
	_, _ = io.Copy(io.Discard, rsp.Body)
	if rsp.StatusCode == http.StatusServiceUnavailable {
		return fmt.Errorf("%w: %s", client.ErrServerShuttingDown, rsp.Status)
	}
	if rsp.StatusCode < 200 || rsp.StatusCode >= 300 {
		return fmt.Errorf("server health check failed: %s", rsp.Status)
	}
	return nil
}
