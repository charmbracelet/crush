package mcp

import (
	"context"
	"maps"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// TestManager_IsolatesWorkspaces guards against MCP state being shared
// between the apps of one process. A server hosts one app, and so one
// Manager, per workspace: each must see and call only the servers in its
// own config, a same-named server in each must reach its own child, and
// closing one must stop only its own servers.
func TestManager_IsolatesWorkspaces(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	require.NoError(t, err)
	server := func(id string) config.MCPConfig {
		return config.MCPConfig{
			Type:    config.MCPStdio,
			Command: exe,
			Env:     map[string]string{stdioServerEnv: "1", stdioServerIDEnv: id},
		}
	}
	cfgA := config.NewTestStore(&config.Config{Options: &config.Options{}, MCP: config.MCPs{
		"shared": server("a-shared"),
		"only-a": server("only-a"),
	}})
	cfgB := config.NewTestStore(&config.Config{Options: &config.Options{}, MCP: config.MCPs{
		"shared": server("b-shared"),
		"only-b": server("only-b"),
	}})

	mgrA, mgrB := NewManager(cfgA), NewManager(cfgB)
	t.Cleanup(func() {
		_ = mgrA.Close(context.Background())
		_ = mgrB.Close(context.Background())
	})
	mgrA.Initialize(t.Context(), nil, nil)
	mgrB.Initialize(t.Context(), nil, nil)

	servers := func(mgr *Manager) []string {
		return slices.Sorted(maps.Keys(maps.Collect(mgr.Tools())))
	}
	require.Equal(t, []string{"only-a", "shared"}, servers(mgrA))
	require.Equal(t, []string{"only-b", "shared"}, servers(mgrB))
	require.Equal(t, []string{"only-a", "shared"}, slices.Sorted(maps.Keys(mgrA.GetStates())))
	require.Equal(t, []string{"only-b", "shared"}, slices.Sorted(maps.Keys(mgrB.GetStates())))

	whoami := func(mgr *Manager, name string) (string, error) {
		res, err := mgr.RunTool(t.Context(), name, "whoami", "{}")
		return res.Content, err
	}
	for _, tc := range []struct {
		mgr  *Manager
		name string
		want string
	}{
		{mgrA, "shared", "a-shared"},
		{mgrA, "only-a", "only-a"},
		{mgrB, "shared", "b-shared"},
		{mgrB, "only-b", "only-b"},
	} {
		got, err := whoami(tc.mgr, tc.name)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
	_, err = whoami(mgrA, "only-b")
	require.Error(t, err, "a Manager must not call another Manager's server")
	_, err = whoami(mgrB, "only-a")
	require.Error(t, err, "a Manager must not call another Manager's server")

	sharedA, ok := mgrA.sessions.Get("shared")
	require.True(t, ok)
	onlyA, ok := mgrA.sessions.Get("only-a")
	require.True(t, ok)

	require.NoError(t, mgrA.Close(t.Context()))
	for _, sess := range []*ClientSession{sharedA, onlyA} {
		require.Error(t, pingSession(t.Context(), sess, 5*time.Second),
			"Close must stop the Manager's own servers")
	}
	for _, name := range []string{"shared", "only-b"} {
		sess, ok := mgrB.sessions.Get(name)
		require.True(t, ok, "Close must leave another Manager's sessions registered")
		require.NoError(t, pingSession(t.Context(), sess, 5*time.Second),
			"Close must leave another Manager's servers running")
	}
	got, err := whoami(mgrB, "shared")
	require.NoError(t, err)
	require.Equal(t, "b-shared", got)
}

// blockingSession returns a live session whose server blocks tools/list until
// release closes, signalling entered when it starts blocking.
func blockingSession(t *testing.T, entered chan<- struct{}, release <-chan struct{}) *ClientSession {
	t.Helper()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := mcp.NewServer(&mcp.Implementation{Name: "srv"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "send_message"},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/list" {
				entered <- struct{}{}
				<-release
			}
			return next(ctx, method, req)
		}
	})
	serverSession, err := server.Connect(context.Background(), serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	clientSession, err := mcp.NewClient(&mcp.Implementation{Name: "crush-test"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	return &ClientSession{ClientSession: clientSession, cancel: cancel}
}

// TestConnect_TeardownMidConnectWins guards the commit race: a teardown or
// Close that lands while a connect is in flight must win, so the attempt
// neither registers its session or tools nor publishes StateConnected.
func TestConnect_TeardownMidConnectWins(t *testing.T) {
	t.Parallel()
	const name = "slow"
	for _, tc := range []struct {
		desc      string
		inConnect bool // block in newSession rather than in tools/list
		teardown  func(*Manager)
		wantState State
		wantEntry bool
	}{
		{"disable during connect", true, func(m *Manager) { require.NoError(t, m.DisableSingle(name)) }, StateDisabled, true},
		{"disable during registration", false, func(m *Manager) { require.NoError(t, m.DisableSingle(name)) }, StateDisabled, true},
		{"close during registration", false, func(m *Manager) { require.NoError(t, m.Close(t.Context())) }, 0, false},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			cfg := config.NewTestStore(&config.Config{Options: &config.Options{}, MCP: config.MCPs{name: {Type: config.MCPStdio}}})
			mgr := NewManager(cfg)
			entered, release := make(chan struct{}, 1), make(chan struct{})
			var sess *ClientSession
			if tc.inConnect {
				sess, _ = liveSession(t, "send_message")
			} else {
				sess = blockingSession(t, entered, release)
			}
			mgr.newSession = func(context.Context, string, config.MCPConfig, config.VariableResolver, bool) (*ClientSession, error) {
				if tc.inConnect {
					entered <- struct{}{}
					<-release
				}
				return sess, nil
			}

			done := make(chan error, 1)
			go func() { done <- mgr.InitializeSingle(t.Context(), name) }()
			<-entered
			tc.teardown(mgr)
			close(release)
			require.ErrorIs(t, <-done, context.Canceled)

			info, ok := mgr.GetState(name)
			require.Equal(t, tc.wantEntry, ok)
			require.Equal(t, tc.wantState, info.State)
			_, ok = mgr.sessions.Get(name)
			require.False(t, ok, "a superseded attempt must not register its session")
			_, ok = mgr.tools.Get(name)
			require.False(t, ok, "a superseded attempt must not register its tools")
			require.Error(t, pingSession(t.Context(), sess, time.Second), "the discarded session must be closed")
			require.NoError(t, mgr.Close(t.Context()), "a second Close must be a no-op")
		})
	}
}

// A turn reads the server states through the app's Manager. When there is no
// Manager the answer is "no servers", not a crash.
func TestNilManagerReportsNoServers(t *testing.T) {
	t.Parallel()

	var mgr *Manager
	require.Nil(t, mgr.GetStates())

	info, ok := mgr.GetState("linear")
	require.False(t, ok)
	require.Equal(t, ClientInfo{}, info)
}

// A session can add a server while Crush starts. Starting it again would
// replace the connection the session already uses.
func TestInitializeLeavesSessionServersAlone(t *testing.T) {
	t.Parallel()
	cfg := config.NewTestStore(&config.Config{Options: &config.Options{}, MCP: config.MCPs{"configured": {Type: config.MCPStdio}}})
	require.True(t, cfg.AddSessionMCP("added", "session", config.MCPConfig{Type: config.MCPStdio}))
	mgr := NewManager(cfg)
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	var mu sync.Mutex
	starts := map[string]int{}
	mgr.newSession = func(_ context.Context, name string, _ config.MCPConfig, _ config.VariableResolver, _ bool) (*ClientSession, error) {
		mu.Lock()
		defer mu.Unlock()
		starts[name]++
		sess, _ := liveSession(t, "a_tool")
		return sess, nil
	}

	require.NoError(t, mgr.InitializeSingle(t.Context(), "added"))
	added, _ := mgr.sessions.Get("added")
	mgr.Initialize(t.Context(), nil, nil)

	require.Equal(t, map[string]int{"configured": 1, "added": 1}, starts)
	after, _ := mgr.sessions.Get("added")
	require.Same(t, added, after)
}
