package sdk

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// socketHost stands in for the HTTP host on Unix sockets and named pipes,
// which have none.
const socketHost = "api.crush.localhost"

// Client is a connection to a Crush server. It is safe for concurrent use.
//
// The server knows each Client by an ID of its own, which holds the
// workspaces the Client opens. [Client.Close] releases them.
type Client struct {
	host    string
	network string
	addr    string
	id      string
	http    *http.Client
	server  *embeddedServer // Set when the Client owns its server.

	mu          sync.Mutex
	closed      bool
	workspaces  map[*Workspace]struct{}
	unsupported map[string]bool // Features the server turned out to lack.
}

// Connect connects to a running Crush server at host, such as
// "unix:///tmp/crush.sock", "npipe:////./pipe/crush.sock" or
// "http://127.0.0.1:8080". An empty host means [DefaultHost], the server
// the crush CLI uses.
//
// Connect fails if the server does not answer a health check. On Unix
// sockets and named pipes it also refuses a server run by another user.
func Connect(ctx context.Context, host string) (*Client, error) {
	c, err := newClient(host)
	if err != nil {
		return nil, err
	}
	if err := c.Health(ctx); err != nil {
		c.http.CloseIdleConnections()
		return nil, fmt.Errorf("crush: server at %s is not reachable: %w", c.host, err)
	}
	return c, nil
}

func newClient(host string) (*Client, error) {
	if host == "" {
		host = DefaultHost()
	}
	network, addr, err := parseHost(host)
	if err != nil {
		return nil, err
	}
	c := &Client{
		host:        host,
		network:     network,
		addr:        addr,
		id:          newID(),
		workspaces:  make(map[*Workspace]struct{}),
		unsupported: make(map[string]bool),
	}
	c.http = &http.Client{Transport: &http.Transport{
		DialContext:        c.dial,
		IdleConnTimeout:    90 * time.Second,
		DisableCompression: network != "tcp",
	}}
	return c, nil
}

// ID returns the ID the server knows this Client by, as found in
// [ClientSessionEvent].
func (c *Client) ID() string {
	return c.id
}

// Host returns the address of the server, in the form [Connect] accepts.
// It can be handed to `crush --host` to attach the TUI to the same server.
func (c *Client) Host() string {
	return c.host
}

// Health reports whether the server is up and accepting work.
func (c *Client) Health(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/health", nil, nil, nil)
}

// VersionInfo describes the build of a Crush server.
type VersionInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	GoVersion string `json:"go_version"`
	Platform  string `json:"platform"`
}

// Version returns the server's version.
func (c *Client) Version(ctx context.Context) (VersionInfo, error) {
	var v VersionInfo
	err := c.do(ctx, http.MethodGet, "/version", nil, nil, &v)
	return v, err
}

// Close closes every workspace the Client opened and tells the server the
// Client is gone. A Client from [StartServer] also stops its server.
// Closing an already closed Client does nothing.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	open := make([]*Workspace, 0, len(c.workspaces))
	for w := range c.workspaces {
		open = append(open, w)
	}
	c.mu.Unlock()

	var errs []error
	for _, w := range open {
		errs = append(errs, w.Close())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Retiring releases every claim the Client holds, including those of
	// a workspace whose close failed above.
	if err := c.optional(ctx, "retire client", http.MethodDelete, "/clients/"+c.id, nil, nil, nil); err != nil && !errors.Is(err, ErrNotFound) {
		errs = append(errs, err)
	}
	if c.server != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		errs = append(errs, c.server.stop(stopCtx, c))
	}
	c.http.CloseIdleConnections()
	return errors.Join(errs...)
}

// dial connects to the server. Unix sockets and named pipes live at
// predictable addresses that another local user could claim first, and
// requests carry prompts and environment variables, so a server not run by
// the current user is refused before anything is sent.
func (c *Client) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	switch c.network {
	case "npipe":
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return dialPipeContext(ctx, c.addr)
	case "unix":
		var d net.Dialer
		conn, err := d.DialContext(ctx, "unix", c.addr)
		if err != nil {
			return nil, err
		}
		if err := verifyUnixPeer(conn, c.addr); err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	default:
		d := net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
		return d.DialContext(ctx, "tcp", c.addr)
	}
}

// do sends a request with in, if not nil, as its JSON body, and decodes the
// JSON response into out, if not nil. path is relative to /v1 and must
// already be escaped.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("crush: encode %s %s request: %w", method, path, err)
		}
		body = bytes.NewReader(b)
	}
	rsp, err := c.send(ctx, method, path, query, body)
	if err != nil {
		return err
	}
	defer rsp.Body.Close()
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(rsp.Body).Decode(out); err != nil {
		return fmt.Errorf("crush: decode %s %s response: %w", method, path, err)
	}
	return nil
}

// send sends a request and returns the response if its status is a 2xx,
// and an [*APIError] otherwise. The caller closes the response body.
func (c *Client) send(ctx context.Context, method, path string, query url.Values, body io.Reader) (*http.Response, error) {
	host := c.addr
	if c.network != "tcp" {
		host = socketHost
	}
	u := "http://" + host + "/v1" + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, fmt.Errorf("crush: %s %s: %w", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rsp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("crush: %s %s: %w", method, path, err)
	}
	if rsp.StatusCode/100 != 2 {
		defer rsp.Body.Close()
		return nil, readAPIError(rsp)
	}
	return rsp, nil
}

// readAPIError turns an error response into an [*APIError]. The server
// answers errors as {"message": "..."}; anything else is kept as text.
//
// The server's handlers answer in JSON, while its router answers a route
// it does not have with a plain 404 or 405, which is how a server that
// predates a feature shows it.
func readAPIError(rsp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(rsp.Body, 64<<10))
	var body struct {
		Message string `json:"message"`
	}
	isJSON := json.Unmarshal(b, &body) == nil && body.Message != ""
	if !isJSON {
		body.Message = strings.TrimSpace(string(b))
	}
	return &APIError{
		StatusCode: rsp.StatusCode,
		Message:    body.Message,
		unsupported: !isJSON && (rsp.StatusCode == http.StatusNotFound ||
			rsp.StatusCode == http.StatusMethodNotAllowed),
	}
}

// optional sends a request for a feature older servers may lack. If the
// server does not support it, the request is skipped and optional returns
// nil. That is logged at debug level, to [slog.Default], and later requests
// for the feature are not sent at all, until a workspace stream reconnects
// to what may be a newer server.
func (c *Client) optional(ctx context.Context, feature, method, path string, query url.Values, in, out any) error {
	c.mu.Lock()
	skip := c.unsupported[feature]
	c.mu.Unlock()
	if skip {
		return nil
	}
	err := c.do(ctx, method, path, query, in, out)
	if !errors.Is(err, ErrUnsupported) {
		return err
	}
	slog.Debug("Crush SDK: feature not supported by the current server, skipping", "feature", feature)
	c.mu.Lock()
	c.unsupported[feature] = true
	c.mu.Unlock()
	return nil
}

// probeAgain forgets which features the server lacked, for a server that
// may have been replaced.
func (c *Client) probeAgain() {
	c.mu.Lock()
	clear(c.unsupported)
	c.mu.Unlock()
}

// newID returns a random version 4 UUID, the form the server requires for
// client and run IDs.
func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
