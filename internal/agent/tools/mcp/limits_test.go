package mcp

import (
	"context"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// These make the stdio test server's break tool stop it from reading, or slow
// that down.
const (
	stopReading = "reading"
	readSlowly  = "slowly"
)

// breakable gives the stdio test server a break tool, which makes it hang on
// a method or stop reading, and returns the transport to run it on.
func breakable(server *mcp.Server) mcp.Transport {
	var broken atomic.Value
	hangIf := func(what string) {
		if broken.Load() == what {
			select {}
		}
	}
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			hangIf(method)
			return next(ctx, method, req)
		}
	})
	type args struct {
		What string `json:"what"`
	}
	mcp.AddTool(server, &mcp.Tool{Name: "break"}, func(_ context.Context, _ *mcp.CallToolRequest, a args) (*mcp.CallToolResult, any, error) {
		broken.Store(a.What)
		return &mcp.CallToolResult{}, nil, nil
	})
	return &mcp.IOTransport{Reader: breakableReader{os.Stdin, &broken}, Writer: os.Stdout}
}

type breakableReader struct {
	io.ReadCloser
	broken *atomic.Value
}

func (r breakableReader) Read(p []byte) (int, error) {
	switch r.broken.Load() {
	case stopReading:
		// Stop partway through a long message. The health check before it must
		// get its answer, or a working server takes over too soon.
		n, err := r.ReadCloser.Read(p)
		if n > 0 && p[n-1] != '\n' {
			select {}
		}
		return n, err
	case readSlowly:
		time.Sleep(20 * time.Millisecond)
		p = p[:min(len(p), 32<<10)]
	}
	return r.ReadCloser.Read(p)
}

// startBreakable connects to a stdio test server and breaks it.
func startBreakable(t *testing.T, m config.MCPConfig, what string) *Manager {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	m.Type, m.Command = config.MCPStdio, exe
	m.Env = map[string]string{stdioServerEnv: "1", stdioServerIDEnv: "fine"}
	mgr := NewManager(config.NewTestStore(&config.Config{
		Options: &config.Options{DataDirectory: t.TempDir()},
		MCP:     config.MCPs{"srv": m},
	}))
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	require.NoError(t, mgr.InitializeSingle(t.Context(), "srv"))
	_, err = mgr.RunTool(t.Context(), "srv", "break", `{"what":"`+what+`"}`)
	require.NoError(t, err)
	return mgr
}

// endsSoon fails the test when call hangs, instead of hanging with it.
func endsSoon(t *testing.T, call func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-time.After(20 * time.Second):
		require.FailNow(t, "the call never ended")
		return nil
	}
}

func TestToolCallTimesOut(t *testing.T) {
	t.Parallel()
	mgr := startBreakable(t, config.MCPConfig{ToolTimeout: new(1)}, "tools/call")
	err := endsSoon(t, func() error {
		_, err := mgr.RunTool(t.Context(), "srv", "whoami", "{}")
		return err
	})
	require.EqualError(t, err, `MCP server "srv" did not answer tools/call within 1s (the user can raise its tool_timeout setting): context deadline exceeded`)
	require.NoError(t, mgr.RefreshTools(t.Context(), "srv"), "the session stays usable")
}

func TestRefreshTimesOut(t *testing.T) {
	t.Parallel()
	mgr := startBreakable(t, config.MCPConfig{Timeout: 2}, "tools/list")
	err := endsSoon(t, func() error { return mgr.RefreshTools(t.Context(), "srv") })
	require.ErrorContains(t, err, "did not answer tools/list within 2s")
	require.True(t, IsRequestTimeout(err))
	_, err = mgr.RunTool(t.Context(), "srv", "whoami", "{}")
	require.NoError(t, err, "a slow answer does not close the session")
}

func TestStaleListIsRefreshedOnceMore(t *testing.T) {
	t.Parallel()
	mgr := startBreakable(t, config.MCPConfig{}, "")
	var lists atomic.Int32
	slow := func(context.Context, *ClientSession) (int, error) {
		lists.Add(1)
		return 0, context.DeadlineExceeded
	}
	require.Error(t, mgr.refresh(t.Context(), "srv", "tools", func(c *Counts) *int { return &c.Tools }, slow))
	require.EqualValues(t, 1, lists.Load())
	for range 3 {
		_, err := mgr.RunTool(t.Context(), "srv", "whoami", "{}")
		require.NoError(t, err)
		require.Eventually(t, func() bool { return lists.Load() == 2 }, 10*time.Second, 5*time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	require.EqualValues(t, 2, lists.Load(), "a slow server is not asked after every call")
}

func TestRefreshThatNeedsASignInKeepsTheSession(t *testing.T) {
	t.Parallel()
	mgr := startBreakable(t, config.MCPConfig{}, "")
	require.Error(t, mgr.refresh(t.Context(), "srv", "tools", func(c *Counts) *int { return &c.Tools }, func(context.Context, *ClientSession) (int, error) {
		return 0, mcpoauth.ErrInteractiveAuthRequired
	}))
	_, ok := mgr.sessions.Get("srv")
	require.True(t, ok, "the next call renews it, and asks the user to sign in")
}

func TestStoppedRefreshSparesTheServer(t *testing.T) {
	t.Parallel()
	mgr := startBreakable(t, config.MCPConfig{}, "tools/list")
	session, _ := mgr.sessions.Get("srv")
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	require.ErrorIs(t, endsSoon(t, func() error { return mgr.RefreshTools(ctx, "srv") }), context.Canceled)
	after, _ := mgr.sessions.Get("srv")
	require.Same(t, session, after)
}

func TestStoppedCallDoesNotWaitForARefresh(t *testing.T) {
	t.Parallel()
	mgr := startBreakable(t, config.MCPConfig{}, "")
	session, _ := mgr.sessions.Get("srv")
	closeSession("srv", session) // So that the call has to renew it.
	refreshed, err := mgr.lockRenewal(t.Context(), "srv")
	require.NoError(t, err)
	defer refreshed()

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, endsSoon(t, func() error {
		_, err := mgr.RunTool(ctx, "srv", "whoami", "{}")
		return err
	}), context.DeadlineExceeded)
}

// Ending a request must not end a server that is still reading it.
func TestCancelSparesAServerThatReadsSlowly(t *testing.T) {
	t.Parallel()
	mgr := startBreakable(t, config.MCPConfig{}, readSlowly)
	session, _ := mgr.sessions.Get("srv")

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := mgr.RunTool(ctx, "srv", "whoami", `{"text":"`+strings.Repeat("x", 4<<20)+`"}`)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	_, err = mgr.RunTool(t.Context(), "srv", "whoami", "{}")
	require.NoError(t, err)
	after, _ := mgr.sessions.Get("srv")
	require.Same(t, session, after, "the server keeps running")
}

// slowConn takes three seconds to write a message.
type slowConn struct {
	mcp.Connection
	wrote []string
}

func (c *slowConn) Write(_ context.Context, msg jsonrpc.Message) error {
	time.Sleep(3 * time.Second)
	c.wrote = append(c.wrote, msg.(*jsonrpc.Request).Method)
	return nil
}

func TestStdioWritesEndWithTheirContext(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		slow := &slowConn{}
		conn := stdioConn{slow, make(chan struct{}, 1)}
		write := func(method string, limit time.Duration) (time.Duration, error) {
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			started := time.Now()
			id, err := jsonrpc.MakeID(method)
			require.NoError(t, err)
			err = conn.Write(ctx, &jsonrpc.Request{ID: id, Method: method})
			return time.Since(started), err
		}

		var wg sync.WaitGroup
		wg.Go(func() {
			_, err := write("patient", time.Minute)
			require.NoError(t, err)
		})
		synctest.Wait()
		took, err := write("gives up in line", time.Second)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, time.Second, took)
		wg.Wait()

		took, err = write("gives up while written", time.Second)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, time.Second, took)
		_, err = write("next", time.Minute)
		require.NoError(t, err)
		require.Equal(t, []string{"patient", "gives up while written", "notifications/cancelled", "next"}, slow.wrote)
	})
}

// A server that stops reading blocks a write larger than the pipe's buffer,
// and with it every later request.
func TestServerThatStopsReadingIsReplaced(t *testing.T) {
	t.Parallel()
	huge := `{"text":"` + strings.Repeat("x", 4<<20) + `"}`

	for name, call := range map[string]func(*testing.T, *Manager) error{
		"when the call times out": func(t *testing.T, mgr *Manager) error {
			_, err := mgr.RunTool(t.Context(), "srv", "whoami", huge)
			require.ErrorContains(t, err, "did not answer tools/call within 2s")
			return err
		},
		"when the user stops it": func(t *testing.T, mgr *Manager) error {
			ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
			defer cancel()
			_, err := mgr.RunTool(ctx, "srv", "whoami", huge)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mgr := startBreakable(t, config.MCPConfig{ToolTimeout: new(2)}, stopReading)
			stuck, _ := mgr.sessions.Get("srv")
			require.Error(t, endsSoon(t, func() error { return call(t, mgr) }))
			err := endsSoon(t, func() error {
				_, err := mgr.RunTool(t.Context(), "srv", "whoami", "{}")
				return err
			})
			require.NoError(t, err)
			after, _ := mgr.sessions.Get("srv")
			require.NotSame(t, stuck, after, "a new server takes over")
		})
	}
}

func TestLimitRequests(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		m      config.MCPConfig
		method string
		takes  time.Duration
		ok     bool
	}{
		"slow tool":      {config.MCPConfig{}, "tools/call", 9 * time.Minute, true},
		"stuck tool":     {config.MCPConfig{}, "tools/call", 11 * time.Minute, false},
		"raised limit":   {config.MCPConfig{ToolTimeout: new(1800)}, "tools/call", 11 * time.Minute, true},
		"no limit":       {config.MCPConfig{ToolTimeout: new(0)}, "resources/read", 24 * time.Hour, true},
		"stuck list":     {config.MCPConfig{ToolTimeout: new(0)}, "tools/list", 11 * time.Second, false},
		"other requests": {config.MCPConfig{}, "subscriptions/listen", 24 * time.Hour, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				_, err := limitRequests("srv", tt.m, nil)(func(ctx context.Context, _ string, _ mcp.Request) (mcp.Result, error) {
					select {
					case <-time.After(tt.takes):
						return nil, nil
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				})(t.Context(), tt.method, nil)
				require.Equal(t, tt.ok, err == nil, err)
			})
		})
	}

	oauth := config.MCPConfig{OAuth: true}
	handler := func(interactive bool) *mcpoauth.Handler {
		h, err := mcpoauth.NewHandler("srv", "https://example.com", nil, nil, nil, interactive, 0)
		require.NoError(t, err)
		return h
	}
	limit, hint := requestLimit(t.Context(), "tools/list", oauth, handler(true))
	require.Greater(t, limit, 5*time.Minute, "the user may be signing in")
	require.Empty(t, hint, "no setting changes this")
	limit, _ = requestLimit(mcpoauth.WithoutInteractive(t.Context()), "tools/list", oauth, handler(true))
	require.Equal(t, 30*time.Second, limit, "nobody can sign in")
	limit, _ = requestLimit(t.Context(), "tools/list", oauth, handler(false))
	require.Equal(t, 30*time.Second, limit, "nobody can sign in")

	limit, _ = requestLimit(t.Context(), "tools/call", config.MCPConfig{ToolTimeout: new(math.MaxInt)}, nil)
	require.Greater(t, limit, 24*time.Hour, "does not overflow")
}
