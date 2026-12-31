package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/config"
)

// maxUnixSocketPathLen is the maximum length of a Unix domain socket
// path. The macOS sun_path field is 104 bytes; Linux allows 108. We
// use 104 so the resulting path is portable across both platforms.
const maxUnixSocketPathLen = 104

// selfShutdownTimeout bounds a shutdown the server starts on its own. It
// is the budget `crush server` gives the shutdown a signal starts.
const selfShutdownTimeout = 15 * time.Second

// readHeaderTimeout stops a client holding a connection open by never finishing its headers.
const readHeaderTimeout = 10 * time.Second

// ErrServerClosed is returned when the server is closed.
var ErrServerClosed = http.ErrServerClosed

// ParseHostURL parses a host URL into a [url.URL]. The scheme is lowercased,
// and "http" is accepted as an alias for "tcp" and normalized to it.
//
// A relative unix socket path is made absolute against the current
// directory, so the address keeps naming the same socket after the process
// changes directory, as the client does for --cwd with a local server.
func ParseHostURL(host string) (*url.URL, error) {
	proto, addr, ok := strings.Cut(host, "://")
	if !ok {
		return nil, fmt.Errorf("invalid host format: %s", host)
	}
	proto = strings.ToLower(proto)
	if proto == "http" {
		proto = "tcp"
	}

	if proto == "unix" && addr != "" && !filepath.IsAbs(addr) && !isAbstractSocket(addr) {
		abs, err := filepath.Abs(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid unix socket path: %w", err)
		}
		addr = abs
	}

	var basePath string
	if proto == "tcp" {
		parsed, err := url.Parse("tcp://" + addr)
		if err != nil {
			return nil, fmt.Errorf("invalid tcp address: %v", err)
		}
		addr = parsed.Host
		basePath = parsed.Path
	}
	return &url.URL{
		Scheme: proto,
		Host:   addr,
		Path:   basePath,
	}, nil
}

// isAbstractSocket reports whether addr names a Linux abstract unix socket.
func isAbstractSocket(addr string) bool {
	return runtime.GOOS == "linux" && strings.HasPrefix(addr, "@")
}

// IsTCP reports whether u names a TCP address.
func IsTCP(u *url.URL) bool {
	return u.Scheme == "tcp" || u.Scheme == "tcp4" || u.Scheme == "tcp6"
}

// isLoopback reports whether host resolves only to loopback addresses.
func isLoopback(ctx context.Context, host string) (bool, error) {
	if host == "" {
		return false, nil
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.IsLoopback(), nil
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return false, err
	}
	return len(addrs) > 0 && !slices.ContainsFunc(addrs, func(a netip.Addr) bool { return !a.IsLoopback() }), nil
}

// CheckLoopback fails unless u is a unix socket, a named pipe, or a TCP
// address whose host resolves only to loopback addresses.
func CheckLoopback(ctx context.Context, u *url.URL) error {
	switch {
	case u.Scheme == "unix" || u.Scheme == "npipe":
		return nil
	case !IsTCP(u):
		return fmt.Errorf("refusing to listen on unsupported network %q; pass --allow-remote to do it anyway", u.Scheme)
	}
	host, _, err := net.SplitHostPort(u.Host)
	if err != nil {
		return fmt.Errorf("invalid server host: %v", err)
	}
	loopback, err := isLoopback(ctx, host)
	if err != nil {
		return fmt.Errorf("invalid server host: %v", err)
	}
	if !loopback {
		return fmt.Errorf("refusing to listen on %s beyond loopback: traffic is not encrypted, and unless %s is set anyone who connects can run commands as you; pass --allow-remote to do it anyway", u.Host, config.ServerTokenEnv)
	}
	return nil
}

// Server represents a Crush server bound to a specific address.
type Server struct {
	// Addr can be a TCP address, a Unix socket path, or a Windows named pipe.
	Addr    string
	network string

	// token is what clients must send, or empty to let anyone in. See
	// [Server.RequireToken].
	token string

	h  *http.Server
	ln net.Listener
	// cancelRequests cancels the context every request derives from.
	cancelRequests context.CancelFunc

	backend *backend.Backend
	logger  *slog.Logger

	// selfShutdown runs the shutdown the backend asks for at most once.
	// selfShutdownStarted is set before that shutdown begins and
	// selfShutdownDone is closed once it has finished, so [Server.Serve]
	// can wait for it.
	selfShutdown        sync.Once
	selfShutdownStarted atomic.Bool
	selfShutdownDone    chan struct{}

	// dialToken and dialCfg configure a server on [NetworkDial].
	dialToken string
	dialCfg   dialConfig
	// dialLn is the listener of a server on [NetworkDial] once it runs.
	dialLn atomic.Pointer[dialListener]
}

// SetLogger sets the logger for the server.
func (s *Server) SetLogger(logger *slog.Logger) {
	s.logger = logger
}

// DisableIdleShutdown keeps the server running when it goes idle. A server
// spawned on demand by a client shuts down once idle so it cannot outlive
// the client; one started explicitly with `crush server` was asked for on
// purpose and runs until it is stopped.
func (s *Server) DisableIdleShutdown() {
	s.backend.DisableIdleShutdown()
}

// DisableWorkspaceAutoClose keeps workspaces hosted after their clients
// disconnect, retire, or fail to attach before the creation grace expires.
// An explicitly started server hosts headless work whose creating process
// may exit; workspaces stay open until explicitly deleted or the server
// shuts down. A server spawned on demand retains lifecycle-based reaping.
func (s *Server) DisableWorkspaceAutoClose() {
	s.backend.DisableWorkspaceAutoClose()
}

// Backend returns the server's backend. Intended for integration tests
// that drive lifecycle transitions (detach, grace tuning) against a live
// HTTP surface.
func (s *Server) Backend() *backend.Backend {
	return s.backend
}

// DefaultServer returns a new [Server] with the default address.
func DefaultServer(cfg *config.ConfigStore) *Server {
	hostURL, err := ParseHostURL(DefaultHost())
	if err != nil {
		panic("invalid default host")
	}
	return NewServer(cfg, hostURL.Scheme, hostURL.Host)
}

// NewServer creates a new [Server] with the given network and address.
func NewServer(cfg *config.ConfigStore, network, address string) *Server {
	s := new(Server)
	s.Addr = address
	s.network = network
	s.selfShutdownDone = make(chan struct{})

	// The backend is created with a shutdown callback that triggers
	// a graceful server shutdown (e.g. when the last workspace is
	// removed).
	s.backend = backend.New(context.Background(), cfg, network+"://"+address, func() {
		s.shutdownSelf(selfShutdownTimeout)
	})
	s.installHandler()
	if network == "tcp" {
		s.h.Addr = address
	}
	return s
}

// NewDialServer creates a [Server] that dials out to the bridge at
// tunnelURL (ws:// or wss://) instead of listening, presenting token as a
// bearer token. See [NetworkDial].
func NewDialServer(cfg *config.ConfigStore, tunnelURL, token string) (*Server, error) {
	u, err := ParseDialURL(tunnelURL)
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, fmt.Errorf("dialing needs a token in $%s", DialTokenEnv)
	}
	s := NewServer(cfg, NetworkDial, u.String())
	s.dialToken = token
	return s, nil
}

// shutdownSelf starts the graceful shutdown the backend asks for when the
// server has gone idle. The backend can ask more than once (a client's
// request and the idle timer, say), so only the first call does anything.
// [Server.Serve] waits for this shutdown, so it gives up after timeout and
// closes what is left: a request that never finishes must not keep the
// server up for good.
func (s *Server) shutdownSelf(timeout time.Duration) {
	s.selfShutdown.Do(func() {
		s.selfShutdownStarted.Store(true)
		go func() {
			defer close(s.selfShutdownDone)
			slog.Info("Shutting down server...")
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			if err := s.Shutdown(ctx); err != nil {
				slog.Error("Failed to shutdown server", "error", err)
				_ = s.Close()
			}
		}()
	})
}

// installHandler builds the protocol/router around s.backend and
// assigns the resulting http.Server to s.h. Extracted from
// [NewServer] so test harnesses can wire a Server around a
// pre-constructed backend.
func (s *Server) installHandler() {
	var p http.Protocols
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	if s.backend != nil {
		s.backend.SetEventEncoder(encodeEvent)
	}
	// The bridge at the far end of a dial tunnel speaks HTTP/1.1 only.
	p.SetUnencryptedHTTP2(s.network != NetworkDial)
	c := &controllerV1{backend: s.backend, server: s}
	mux := http.NewServeMux()
	for _, e := range c.endpoints() {
		mux.HandleFunc(e.Method()+" "+e.Path(), e.Handler())
	}
	mux.HandleFunc("GET /v1/docs/", c.handleDocsIndex)
	mux.HandleFunc("GET /v1/docs/openapi.json", c.handleDocsSpec)
	// http.Server.Shutdown waits for active requests without ever
	// cancelling them, so requests derive from a context Shutdown can
	// cancel itself.
	baseCtx, cancel := context.WithCancel(context.Background())
	s.cancelRequests = cancel
	// No ReadTimeout/WriteTimeout: they would cut off long-lived event streams.
	s.h = &http.Server{
		Protocols: &p,
		Handler: bodyLimitHandler(mux,
			s.recoverHandler(s.loggingHandler(s.crossOriginHandler(s.authHandler(mux))))),
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
		ReadHeaderTimeout: readHeaderTimeout,
	}
}

// Handler returns the server's HTTP handler. Exposed so test harnesses
// can wrap it in an httptest.Server without going through the
// production listener setup.
func (s *Server) Handler() http.Handler {
	return s.h.Handler
}

// Serve accepts incoming connections on the listener. When the server
// stops itself, Serve returns once that shutdown has finished rather than
// as soon as the listener closes, so a caller that exits on return does
// not cut off the requests the shutdown is still draining.
func (s *Server) Serve(ln net.Listener) error {
	err := s.h.Serve(ln)
	if errors.Is(err, ErrServerClosed) && s.selfShutdownStarted.Load() {
		<-s.selfShutdownDone
	}
	return err
}

// ListenAndServe starts the server and begins accepting connections.
func (s *Server) ListenAndServe() error {
	if s.ln != nil {
		return fmt.Errorf("server already started")
	}
	if s.network == NetworkDial {
		// A bye from the bridge exits through the same graceful shutdown
		// as going idle, which closes the listener and so stops redialing.
		ln, err := newDialListener(s.Addr, s.dialToken, s.dialCfg, s.logger, func() {
			s.shutdownSelf(selfShutdownTimeout)
		})
		if err != nil {
			return err
		}
		// Publish before dialing so only one call ever owns a tunnel.
		if !s.dialLn.CompareAndSwap(nil, ln) {
			return fmt.Errorf("server already started")
		}
		ln.start()
		s.backend.ArmIdleShutdown()
		return s.Serve(ln)
	}
	ln, removedStale, err := listen(s.network, s.Addr)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w", s.Addr, err)
	}
	if removedStale && s.logger != nil {
		s.logger.Warn("Removed stale socket before binding", "address", s.Addr)
	}
	// Start the idle clock now that clients can reach us: a server that
	// never gets a workspace must not outlive the client that spawned it.
	// A server started explicitly with `crush server` has idle shutdown
	// disabled, so this is a no-op there.
	s.backend.ArmIdleShutdown()
	return s.Serve(ln)
}

func (s *Server) closeListener() {
	if s.ln != nil {
		s.ln.Close()
		s.ln = nil
	}
}

// Close force closes all listeners and connections. Unlike [Server.Shutdown]
// it leaves hosted workspaces running.
func (s *Server) Close() error {
	defer func() { s.closeListener() }()
	err := s.h.Close()
	if ln := s.dialLn.Load(); ln != nil {
		ln.abortRelays()
	}
	return err
}

// Shutdown tears down hosted workspaces, then cancels in-flight requests
// and gracefully shuts down the server, waiting for their handlers to
// return. ctx bounds both. The idle-shutdown path relies on the teardown
// being a no-op with none left.
func (s *Server) Shutdown(ctx context.Context) error {
	defer func() { s.closeListener() }()
	err := s.backend.ShutdownWorkspaces(ctx)
	// With the workspaces gone no request has work left to do, and one
	// blocked on its context, such as a running shell command, would
	// otherwise hold the shutdown until ctx expires and then be
	// abandoned. Cancelling only now keeps event streams open to deliver
	// the teardown's final events.
	s.cancelRequests()
	err = errors.Join(err, s.h.Shutdown(ctx))
	// The HTTP server has closed its tunnelled connections; wait for
	// their websockets to finish sending and close.
	if ln := s.dialLn.Load(); ln != nil {
		err = errors.Join(err, ln.drain(ctx))
	}
	return err
}

// ReloadConfig re-reads the server and hosted workspace configs from disk.
func (s *Server) ReloadConfig(ctx context.Context) error {
	return s.backend.ReloadConfig(ctx)
}

func (s *Server) logDebug(r *http.Request, msg string, args ...any) {
	if s.logger != nil {
		s.logger.With(
			slog.String("method", r.Method),
			slog.String("url", r.URL.String()),
			slog.String("remote_addr", r.RemoteAddr),
		).Debug(msg, args...)
	}
}

func (s *Server) logError(r *http.Request, msg string, args ...any) {
	if s.logger != nil {
		s.logger.With(
			slog.String("method", r.Method),
			slog.String("url", r.URL.String()),
			slog.String("remote_addr", r.RemoteAddr),
		).Error(msg, args...)
	}
}
