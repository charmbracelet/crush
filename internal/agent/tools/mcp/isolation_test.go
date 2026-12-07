package mcp

import (
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func testWorkspaceStore(t *testing.T, dir string, mcps config.MCPs) *config.ConfigStore {
	t.Helper()
	cfg := config.NewTestStore(&config.Config{MCP: mcps})
	require.NoError(t, cfg.SetWorkingDir(dir))
	return cfg
}

// TestClientKeyIsolatesWorkspaces pins the identity scheme: two workspaces
// declaring the same server name map to distinct registry entries, while the
// same workspace is stable.
func TestClientKeyIsolatesWorkspaces(t *testing.T) {
	t.Parallel()

	a := clientKey("/ws/a", "srv")
	b := clientKey("/ws/b", "srv")
	require.NotEqual(t, a, b, "same name in different workspaces must not collide")
	require.Equal(t, a, clientKey("/ws/a", "srv"))

	ws, name := splitClientKey(a)
	require.Equal(t, "/ws/a", ws)
	require.Equal(t, "srv", name)

	require.Equal(t, "srv", clientKey("", "srv"), "empty workspace keeps the legacy name-only key")
}

// TestSessionKeySharing pins the sharing rule: identical effective configs
// share a session key (so they share one process), differing configs do not,
// and internally-managed fields are ignored.
func TestSessionKeySharing(t *testing.T) {
	t.Parallel()

	base := config.MCPConfig{Type: config.MCPHttp, URL: "https://example.com/mcp"}
	same := base
	require.Equal(t, sessionKey("srv", base, false), sessionKey("srv", same, false))

	changed := base
	changed.URL = "https://other.com/mcp"
	require.NotEqual(t, sessionKey("srv", base, false), sessionKey("srv", changed, false),
		"a different effective config must not share a session")

	require.NotEqual(t, sessionKey("srv", base, false), sessionKey("srv", base, true),
		"channel opt-in is part of the session identity")

	withToken := base
	withToken.OAuthToken = nil
	require.Equal(t, sessionKey("srv", base, false), sessionKey("srv", withToken, false),
		"internally-managed fields are excluded from the session key")
}

// TestStatesAreScopedPerWorkspace proves the state registry keeps one entry
// per workspace for the same server name instead of overwriting.
func TestStatesAreScopedPerWorkspace(t *testing.T) {
	const name = "scoped-state"
	cfgA := testWorkspaceStore(t, t.TempDir(), config.MCPs{name: {Type: config.MCPHttp}})
	cfgB := testWorkspaceStore(t, t.TempDir(), config.MCPs{name: {Type: config.MCPHttp}})
	keyA := clientKey(workspaceOf(cfgA), name)
	keyB := clientKey(workspaceOf(cfgB), name)
	t.Cleanup(func() {
		states.Del(keyA)
		states.Del(keyB)
	})

	updateState(keyA, StateConnected, nil, nil, Counts{Tools: 1})
	updateState(keyB, StateError, nil, nil, Counts{})

	infoA, ok := GetStateFor(cfgA, name)
	require.True(t, ok)
	require.Equal(t, StateConnected, infoA.State)

	infoB, ok := GetStateFor(cfgB, name)
	require.True(t, ok)
	require.Equal(t, StateError, infoB.State, "workspace B's error must not overwrite A's connected state")

	// GetStatesFor only exposes the caller's workspace.
	require.Contains(t, GetStatesFor(cfgA), name)
	require.Equal(t, StateConnected, GetStatesFor(cfgA)[name].State)
}

// TestSessionLockPrunesWhenIdle proves the per-session-key mutex map does not
// grow for the process lifetime: the entry exists only while a caller holds it.
func TestSessionLockPrunesWhenIdle(t *testing.T) {
	const sk = "prune-test-key"

	unlock := lockSessionKey(sk)
	sessionMusMu.Lock()
	_, exists := sessionMus[sk]
	sessionMusMu.Unlock()
	require.True(t, exists, "entry must exist while held")

	unlock()
	sessionMusMu.Lock()
	_, exists = sessionMus[sk]
	sessionMusMu.Unlock()
	require.False(t, exists, "entry must be pruned once the last caller leaves")
}

// TestDisableSingleIsScopedToWorkspace proves disabling a server in one
// workspace leaves another workspace's client view untouched.
func TestDisableSingleIsScopedToWorkspace(t *testing.T) {
	const name = "scoped-disable"
	cfgA := testWorkspaceStore(t, t.TempDir(), config.MCPs{name: {Type: config.MCPHttp}})
	cfgB := testWorkspaceStore(t, t.TempDir(), config.MCPs{name: {Type: config.MCPHttp}})
	keyA := clientKey(workspaceOf(cfgA), name)
	keyB := clientKey(workspaceOf(cfgB), name)
	t.Cleanup(func() {
		states.Del(keyA)
		states.Del(keyB)
	})

	updateState(keyA, StateConnected, nil, nil, Counts{})
	updateState(keyB, StateConnected, nil, nil, Counts{})

	require.NoError(t, DisableSingle(cfgA, name))

	infoA, ok := GetStateFor(cfgA, name)
	require.True(t, ok)
	require.Equal(t, StateDisabled, infoA.State)

	infoB, ok := GetStateFor(cfgB, name)
	require.True(t, ok)
	require.Equal(t, StateConnected, infoB.State, "disabling in A must not disable B")
}
