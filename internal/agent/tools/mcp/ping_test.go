package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// noPingSession connects to an in-memory server that answers ping with
// MethodNotFound, like a server that never implemented the method.
func noPingSession(t *testing.T) *ClientSession {
	t.Helper()

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := mcp.NewServer(&mcp.Implementation{Name: "no-ping"}, nil)
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "ping" {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "method not found"}
			}
			return next(ctx, method, req)
		}
	})
	serverSession, err := server.Connect(context.Background(), serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	client := mcp.NewClient(&mcp.Implementation{Name: "crush-test"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)

	return &ClientSession{ClientSession: clientSession, cancel: cancel}
}

func TestGetOrRenewClient_KeepsSessionWhenPingUnsupported(t *testing.T) {
	const name = "test-no-ping"

	sess := noPingSession(t)
	cfg := config.NewTestStore(&config.Config{MCP: config.MCPs{name: {Type: config.MCPStdio}}})
	mgr := NewManager(cfg)

	mgr.sessions.Set(name, sess)
	t.Cleanup(func() {
		if s, ok := mgr.sessions.Take(name); ok {
			_ = s.Close()
		}
		mgr.states.Del(name)
	})

	mgr.newSession = func(context.Context, string, config.MCPConfig, config.VariableResolver, bool) (*ClientSession, error) {
		t.Fatal("a server that answers ping with MethodNotFound must not be rebuilt")
		return nil, nil
	}

	for range 3 {
		got, err := mgr.getOrRenewClient(context.Background(), name)
		require.NoError(t, err)
		require.Same(t, sess, got)
	}
}

func TestPingSession_ClosedSessionStillFails(t *testing.T) {
	sess := noPingSession(t)
	require.NoError(t, sess.Close())

	require.Error(t, pingSession(context.Background(), sess, time.Second))
}

// A server that forgot the user's login refuses a ping too. That must not open
// a browser for the few seconds a ping has.
func TestPingSession_DoesNotAskToSignIn(t *testing.T) {
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := mcp.NewServer(&mcp.Implementation{Name: "server"}, nil).Connect(t.Context(), serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })

	asks := true
	client := mcp.NewClient(&mcp.Implementation{Name: "crush-test"}, nil)
	client.AddSendingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			asks = mcpoauth.IsInteractive(ctx)
			return next(ctx, method, req)
		}
	})
	sess, err := client.Connect(t.Context(), clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sess.Close() })

	require.NoError(t, pingSession(mcpoauth.WithInteractive(t.Context()), &ClientSession{ClientSession: sess}, time.Second))
	require.False(t, asks)
}

func TestGetOrRenewClient_KeepsSessionWhenCallerCancels(t *testing.T) {
	const name = "test-cancelled"

	sess := noPingSession(t)
	cfg := config.NewTestStore(&config.Config{MCP: config.MCPs{name: {Type: config.MCPStdio}}})
	mgr := NewManager(cfg)
	mgr.sessions.Set(name, sess)
	t.Cleanup(func() { _ = sess.Close() })
	mgr.newSession = func(context.Context, string, config.MCPConfig, config.VariableResolver, bool) (*ClientSession, error) {
		t.Fatal("a cancelled caller must not rebuild the session")
		return nil, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := mgr.getOrRenewClient(ctx, name)
	require.ErrorIs(t, err, context.Canceled)

	got, err := mgr.getOrRenewClient(context.Background(), name)
	require.NoError(t, err)
	require.Same(t, sess, got)
}

// One ping that goes unanswered is enough to rebuild a session.
func TestGetOrRenewClient_PingsADeadSessionOnce(t *testing.T) {
	const name = "test-hung"

	var pings atomic.Int32
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := mcp.NewServer(&mcp.Implementation{Name: "hung"}, nil)
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "ping" {
				pings.Add(1)
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return next(ctx, method, req)
		}
	})
	serverSession, err := server.Connect(context.Background(), serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	// Newer versions have no ping, so the server would refuse it by itself.
	hung, err := mcp.NewClient(&mcp.Implementation{Name: "crush-test"}, nil).Connect(ctx, clientTransport, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	require.NoError(t, err)

	mgr := NewManager(config.NewTestStore(&config.Config{MCP: config.MCPs{name: {Type: config.MCPStdio, Timeout: 1}}}))
	mgr.sessions.Set(name, &ClientSession{ClientSession: hung, cancel: cancel})
	fresh, _ := liveSession(t, "a_tool")
	mgr.newSession = func(context.Context, string, config.MCPConfig, config.VariableResolver, bool) (*ClientSession, error) {
		return fresh, nil
	}
	got, err := mgr.getOrRenewClient(t.Context(), name)
	require.NoError(t, err)
	require.Same(t, fresh, got)
	require.EqualValues(t, 1, pings.Load())
	require.NoError(t, got.Close())
}

// The newest protocol has no ping, and its servers used to look dead for it.
// One that no longer answers must still be noticed.
func TestGetOrRenewClient_KeepsSessionOnNewestProtocol(t *testing.T) {
	const name = "newest"

	server := mcp.NewServer(&mcp.Implementation{Name: name}, nil)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	hung := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-hung:
			<-t.Context().Done()
		default:
			handler.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(srv.CloseClientConnections)
	mgr := NewManager(config.NewTestStore(&config.Config{MCP: config.MCPs{name: {Type: config.MCPHttp, URL: srv.URL}}}))
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	require.NoError(t, mgr.InitializeSingle(t.Context(), name))
	sess, _ := mgr.sessions.Get(name)
	require.Equal(t, "2026-07-28", sess.InitializeResult().ProtocolVersion)

	got, err := mgr.getOrRenewClient(t.Context(), name)
	require.NoError(t, err)
	require.Same(t, sess, got)

	close(hung)
	require.ErrorIs(t, pingSession(t.Context(), sess, 100*time.Millisecond), context.DeadlineExceeded)
}
