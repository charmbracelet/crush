package workspace_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/server"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

// xdgIsolate redirects HOME and XDG_* to fresh temp dirs so config
// loading does not touch the host's real config.
func xdgIsolate(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
}

// runtimeServer wires the production server handler around an
// httptest.NewServer for integration testing.
type runtimeServer struct {
	srv     *server.Server
	httpSrv *httptest.Server
	host    string
}

func newRuntimeServer(t *testing.T) *runtimeServer {
	t.Helper()
	return newWrappedRuntimeServer(t, func(h http.Handler) http.Handler { return h })
}

// newWrappedRuntimeServer is newRuntimeServer with wrap around the handler.
func newWrappedRuntimeServer(t *testing.T, wrap func(http.Handler) http.Handler) *runtimeServer {
	t.Helper()
	s := server.NewServer(nil, "tcp", "127.0.0.1:0")
	hs := httptest.NewServer(wrap(s.Handler()))
	t.Cleanup(hs.Close)

	u, err := url.Parse(hs.URL)
	require.NoError(t, err)
	return &runtimeServer{srv: s, httpSrv: hs, host: u.Host}
}

func (r *runtimeServer) newClient(t *testing.T, path string) *client.Client {
	t.Helper()
	c, err := client.NewClient(path, "tcp", r.host)
	require.NoError(t, err)
	// Retire the client during cleanup so the server releases every
	// claim it holds and tears the workspace down at once, closing the
	// pooled DB connection. Without this a test that leaves clients
	// attached (the SSE cache tests never shut theirs down) keeps the
	// workspace, and its open crush.db, alive past t.TempDir cleanup,
	// which Windows cannot remove while the file is locked.
	t.Cleanup(func() { _ = c.RetireClient(context.Background()) })
	return c
}

// TestClientWorkspace_ConfigChangedRefreshesSiblingCache is the
// cross-client refresh end-to-end test required by PLAN item 4. Two
// ClientWorkspace instances pointed at the same backend workspace
// subscribe to events; when one mutates configuration via the server,
// the other's cached Config snapshot reflects the new value without
// a manual refresh.
func TestClientWorkspace_ConfigChangedRefreshesSiblingCache(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)

	cwd := t.TempDir()
	dataDir := t.TempDir()

	cA := rt.newClient(t, cwd)
	cB := rt.newClient(t, cwd)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	wsProto, err := cA.CreateWorkspace(ctx, proto.Workspace{Path: cwd, DataDir: dataDir})
	require.NoError(t, err)
	// Client B joins the same workspace by path; the server
	// deduplicates and returns the existing workspace.
	wsProtoB, err := cB.CreateWorkspace(ctx, proto.Workspace{Path: cwd, DataDir: dataDir})
	require.NoError(t, err)
	require.Equal(t, wsProto.ID, wsProtoB.ID)

	wsA := workspace.NewClientWorkspace(cA, *wsProto)
	wsB := workspace.NewClientWorkspace(cB, *wsProtoB)

	// Both clients attach event streams. They run for the
	// lifetime of the test; cancelling via context tears them
	// down. consumeEvents is exercised by Subscribe in production;
	// here we run it inline so we don't need a real *tea.Program.
	evcA, err := cA.SubscribeEvents(ctx, wsProto.ID)
	require.NoError(t, err)
	evcB, err := cB.SubscribeEvents(ctx, wsProto.ID)
	require.NoError(t, err)

	go wsA.ConsumeEventsForTest(evcA, func(tea.Msg) {})
	go wsB.ConsumeEventsForTest(evcB, func(tea.Msg) {})

	// Pre-condition: neither cache has compact mode enabled yet.
	require.NotNil(t, wsA.Config())
	require.NotNil(t, wsB.Config())
	require.False(t, compactMode(wsA.Config()), "compact mode must start disabled on client A")
	require.False(t, compactMode(wsB.Config()), "compact mode must start disabled on client B")

	// Client A flips a real config-mutating workspace operation
	// (SetCompactMode) via the server. PLAN item 4 acceptance:
	// B's cached ws.Config must reflect this change without restart.
	// SetCompactMode is used over UpdatePreferredModel because the
	// latter's autoReload reverts unknown-provider models back to
	// defaults during configureSelectedModels, which would make the
	// assertion test infrastructure rather than the cache wiring.
	require.NoError(t, wsA.SetCompactMode(config.ScopeGlobal, true))

	// Client A writes and refreshes synchronously inside
	// SetCompactMode, so its cache must already reflect the change.
	// Eventually here absorbs any background work but should pass
	// immediately.
	require.Eventually(t, func() bool { return compactMode(wsA.Config()) },
		3*time.Second, 25*time.Millisecond,
		"client A cache must reflect its own compact-mode mutation")

	// Client B must see the same change via the ConfigChanged SSE
	// event triggering its own cached refresh.
	require.Eventually(t, func() bool { return compactMode(wsB.Config()) },
		3*time.Second, 25*time.Millisecond,
		"client B cache must reflect A's compact-mode mutation via SSE")
}

// compactMode is a tiny accessor that survives nil intermediates so
// the Eventually polling loop can call it on a transient cache state.
func compactMode(cfg *config.Config) bool {
	if cfg == nil || cfg.Options == nil {
		return false
	}
	return cfg.Options.TUI.CompactMode
}

// TestClientWorkspace_ConfigChangedSignalArrives is a smaller test
// that asserts the SSE wiring delivers a ConfigChanged event to the
// raw client subscription. It catches breakage in the
// wrapEvent/decoder bridge independent of the workspace cache.
func TestClientWorkspace_ConfigChangedSignalArrives(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)

	cwd := t.TempDir()
	dataDir := t.TempDir()

	c := rt.newClient(t, cwd)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	wsProto, err := c.CreateWorkspace(ctx, proto.Workspace{Path: cwd, DataDir: dataDir})
	require.NoError(t, err)

	evc, err := c.SubscribeEvents(ctx, wsProto.ID)
	require.NoError(t, err)

	require.NoError(t, c.SetConfigField(ctx, wsProto.ID, config.ScopeGlobal, "options.debug", true))

	gotConfigChanged := false
	deadline := time.After(3 * time.Second)
loop:
	for !gotConfigChanged {
		select {
		case ev, ok := <-evc:
			if !ok {
				break loop
			}
			if cc, isCC := ev.(pubsub.Event[proto.ConfigChanged]); isCC {
				require.Equal(t, wsProto.ID, cc.Payload.WorkspaceID)
				gotConfigChanged = true
			}
		case <-deadline:
			break loop
		}
	}
	require.True(t, gotConfigChanged, "expected ConfigChanged event over SSE")
}

// TestClientWorkspace_GlobalTogglesRefreshCaches covers the Global scope
// of the skill and MCP toggle dialogs. The toggling client must read its
// change back as soon as the call returns, or the dialog re-reads the
// stale config and flips the row back, and a sibling client must pick it
// up from the ConfigChanged event.
func TestClientWorkspace_GlobalTogglesRefreshCaches(t *testing.T) {
	const name = "toggle-probe"
	tests := []struct {
		name     string
		toggle   func(context.Context, *workspace.ClientWorkspace) error
		disabled func(*config.Config) bool
	}{
		{
			name: "skill",
			toggle: func(ctx context.Context, w *workspace.ClientWorkspace) error {
				return w.SkillSetConfigDisabled(ctx, name, true)
			},
			disabled: func(cfg *config.Config) bool {
				return slices.Contains(cfg.Options.DisabledSkills, name)
			},
		},
		{
			name: "mcp",
			toggle: func(ctx context.Context, w *workspace.ClientWorkspace) error {
				return w.MCPSetServerConfigDisabled(ctx, name, true)
			},
			disabled: func(cfg *config.Config) bool {
				return cfg.MCP[name].Disabled
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdgIsolate(t)
			t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
			// The command does not exist, so startup only records an
			// error and no MCP server ever runs.
			globalCfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "crush", "crush.json")
			require.NoError(t, os.MkdirAll(filepath.Dir(globalCfg), 0o755))
			require.NoError(t, os.WriteFile(globalCfg, fmt.Appendf(nil,
				`{"mcp": {%q: {"type": "stdio", "command": "crush-toggle-probe-missing"}}}`, name), 0o644))

			rt := newRuntimeServer(t)
			cwd, dataDir := t.TempDir(), t.TempDir()
			cA, cB := rt.newClient(t, cwd), rt.newClient(t, cwd)
			ctx := t.Context()

			wsProtoA, err := cA.CreateWorkspace(ctx, proto.Workspace{Path: cwd, DataDir: dataDir})
			require.NoError(t, err)
			wsProtoB, err := cB.CreateWorkspace(ctx, proto.Workspace{Path: cwd, DataDir: dataDir})
			require.NoError(t, err)
			require.Equal(t, wsProtoA.ID, wsProtoB.ID)
			wsA := workspace.NewClientWorkspace(cA, *wsProtoA)
			wsB := workspace.NewClientWorkspace(cB, *wsProtoB)

			// Only B listens, so A can see its own toggle only through
			// the refresh that follows the call.
			evc, err := cB.SubscribeEvents(ctx, wsProtoB.ID)
			require.NoError(t, err)
			go wsB.ConsumeEventsForTest(evc, func(tea.Msg) {})

			require.False(t, tt.disabled(wsA.Config()))
			require.False(t, tt.disabled(wsB.Config()))

			require.NoError(t, tt.toggle(ctx, wsA))
			require.True(t, tt.disabled(wsA.Config()),
				"the toggling client must see its global toggle at once")
			require.Eventually(t, func() bool { return tt.disabled(wsB.Config()) },
				3*time.Second, 25*time.Millisecond,
				"a sibling client must see the global toggle via ConfigChanged")
		})
	}
}

// -- Concurrent session lifecycle --
//
// These drive the real HTTP surface, because the bug they cover only
// appears when two sessions share a server: the first client's workspace
// died, and the sibling kept the server (and its 404s) alive so the first
// client never got a fresh start.

// TestServer_ConcurrentSessionsSameDirShareOneWorkspace checks the
// baseline for two sessions in one directory: they share a workspace, and
// one of them leaving must not disturb the other.
func TestServer_ConcurrentSessionsSameDirShareOneWorkspace(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)
	rt.srv.Backend().SetDetachGrace(0)

	cwd, dataDir := t.TempDir(), t.TempDir()
	cA, cB := rt.newClient(t, cwd), rt.newClient(t, cwd)
	ctx := t.Context()

	wsA, err := cA.CreateWorkspace(ctx, proto.Workspace{Path: cwd, DataDir: dataDir})
	require.NoError(t, err)
	wsB, err := cB.CreateWorkspace(ctx, proto.Workspace{Path: cwd, DataDir: dataDir})
	require.NoError(t, err)
	require.Equal(t, wsA.ID, wsB.ID, "same directory must share one workspace")

	// A leaves. B's claim must keep the workspace addressable.
	require.NoError(t, cA.RetireClient(ctx))
	got, err := cB.GetWorkspace(ctx, wsB.ID)
	require.NoError(t, err, "one client leaving must not destroy the shared workspace")
	require.Equal(t, wsB.ID, got.ID)
}

// TestServer_ConcurrentSessionsDifferentDirsAreIndependent is the other
// half: two directories get two workspaces on one server, and retiring
// one client must leave the other's workspace completely alone.
func TestServer_ConcurrentSessionsDifferentDirsAreIndependent(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)
	rt.srv.Backend().SetDetachGrace(0)

	cwdA, cwdB := t.TempDir(), t.TempDir()
	cA, cB := rt.newClient(t, cwdA), rt.newClient(t, cwdB)
	ctx := t.Context()

	wsA, err := cA.CreateWorkspace(ctx, proto.Workspace{Path: cwdA, DataDir: t.TempDir()})
	require.NoError(t, err)
	wsB, err := cB.CreateWorkspace(ctx, proto.Workspace{Path: cwdB, DataDir: t.TempDir()})
	require.NoError(t, err)
	require.NotEqual(t, wsA.ID, wsB.ID)

	require.NoError(t, cA.RetireClient(ctx))

	_, err = cB.GetWorkspace(ctx, wsB.ID)
	require.NoError(t, err, "a sibling session's workspace must survive")
	_, err = cB.GetWorkspace(ctx, wsA.ID)
	require.ErrorIs(t, err, client.ErrNotFound, "the retired client's workspace must be gone")
}

// TestServer_RefusesShutdownWhileWorkspaceLive is the invariant that keeps
// an upgrading client from killing a running session. The refusal has to
// come from the server: a client checking idleness itself needs a second
// round trip that a new session can slip into.
func TestServer_RefusesShutdownWhileWorkspaceLive(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)

	cwd := t.TempDir()
	cLive := rt.newClient(t, cwd)
	ctx := t.Context()

	ws, err := cLive.CreateWorkspace(ctx, proto.Workspace{Path: cwd, DataDir: t.TempDir()})
	require.NoError(t, err)

	// A second client, standing in for one that found a version mismatch.
	err = rt.newClient(t, t.TempDir()).ShutdownServerIfIdle(ctx)
	require.ErrorIs(t, err, client.ErrServerBusy,
		"a server hosting a workspace must refuse to stand down")

	_, err = cLive.GetWorkspace(ctx, ws.ID)
	require.NoError(t, err, "the live session's workspace must be untouched")
}

// TestServer_DetachGraceSurvivesStreamBlip is the server-side half of the
// SSE regression. Cutting the stream used to destroy the workspace
// instantly, so the client's reconnect — 250ms later — came back to an ID
// the server no longer knew, and 404'd from then on.
func TestServer_DetachGraceSurvivesStreamBlip(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)
	rt.srv.Backend().SetDetachGrace(30 * time.Second)

	cwd := t.TempDir()
	c := rt.newClient(t, cwd)

	ws, err := c.CreateWorkspace(t.Context(), proto.Workspace{Path: cwd, DataDir: t.TempDir()})
	require.NoError(t, err)

	streamCtx, killStream := context.WithCancel(t.Context())
	evc, err := c.SubscribeEvents(streamCtx, ws.ID)
	require.NoError(t, err)

	// Cut the stream the way a network blip does: no release first.
	killStream()
	for range evc { //nolint:revive // Drain until the server closes it.
	}

	require.Eventually(t, func() bool {
		_, err := c.GetWorkspace(t.Context(), ws.ID)
		return err == nil
	}, 3*time.Second, 25*time.Millisecond,
		"the workspace must survive the drop so the reconnect can re-attach")

	// The reconnect lands and the workspace is still the same one.
	evc2, err := c.SubscribeEvents(t.Context(), ws.ID)
	require.NoError(t, err, "the client must be able to re-attach to its workspace")
	require.NotNil(t, evc2)
}

// TestClientWorkspace_RecoversAfterServerSideTeardown is the whole bug,
// end to end: the server drops the client's workspace while the server
// itself stays up (a sibling session keeps it alive). The client must
// notice the 404, re-register, and end up on a workspace it can use again
// rather than 404ing forever.
func TestClientWorkspace_RecoversAfterServerSideTeardown(t *testing.T) {
	xdgIsolate(t)
	t.Cleanup(workspace.SetSSEBackoffForTest(5*time.Millisecond, 25*time.Millisecond))

	rt := newRuntimeServer(t)
	rt.srv.Backend().SetDetachGrace(0)

	cwd, dataDir := t.TempDir(), t.TempDir()
	// A sibling session in another directory keeps the server alive, which
	// is what made the 404s permanent instead of self-healing.
	sibling := rt.newClient(t, t.TempDir())
	siblingCwd := t.TempDir()
	_, err := sibling.CreateWorkspace(t.Context(), proto.Workspace{
		Path: siblingCwd, DataDir: t.TempDir(),
	})
	require.NoError(t, err)

	c := rt.newClient(t, cwd)
	wsProto, err := c.CreateWorkspace(t.Context(), proto.Workspace{Path: cwd, DataDir: dataDir})
	require.NoError(t, err)
	originalID := wsProto.ID

	// The server drops the workspace while the client still holds the
	// snapshot naming it. That is what an upgrade, or a teardown racing a
	// stream drop, leaves behind: a live server that answers 404 for the
	// only workspace ID this client knows.
	require.NoError(t, c.DeleteWorkspace(t.Context(), originalID))
	_, err = c.GetWorkspace(t.Context(), originalID)
	require.ErrorIs(t, err, client.ErrNotFound, "the workspace must really be gone")

	ws := workspace.NewClientWorkspace(c, *wsProto)
	done := make(chan struct{})
	go func() {
		ws.RunSubscriptionForTest(func(tea.Msg) {})
		close(done)
	}()

	require.Eventually(t, func() bool {
		id := ws.WorkspaceIDForTest()
		return id != "" && id != originalID
	}, 10*time.Second, 25*time.Millisecond,
		"the client must re-register instead of retrying a workspace the server forgot")

	// The recovered workspace is usable, which is what 404s prevented.
	_, err = ws.ListSessions(t.Context())
	require.NoError(t, err, "the recovered workspace must serve requests again")

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the subscription loop did not stop after Shutdown")
	}
}

// TestClientWorkspace_HostThemeReachesTUI drives a host theme through the
// real server: a TUI that attaches after the host set its theme receives it
// as a HostThemeEvent at once (the attach replay), and a clear arrives as a
// nil theme.
func TestClientWorkspace_HostThemeReachesTUI(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)

	cwd := t.TempDir()
	tui := rt.newClient(t, cwd)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	wsProto, err := tui.CreateWorkspace(ctx, proto.Workspace{Path: cwd, DataDir: t.TempDir()})
	require.NoError(t, err)

	// The host is a separate client that never creates the workspace.
	host := rt.newClient(t, cwd)
	theme := &proto.HostTheme{
		Name:    "charmtone-dark",
		Source:  "superjoy",
		Palette: map[string]string{"primary": "#6B50FF", "bg_base": "#201F26"},
		Syntax:  map[string]string{"keyword": "#00A4FF"},
	}
	st, err := host.SetHostTheme(ctx, wsProto.ID, theme)
	require.NoError(t, err)
	require.True(t, theme.Equal(st.Theme))

	evc, err := tui.SubscribeEvents(ctx, wsProto.ID)
	require.NoError(t, err)
	ws := workspace.NewClientWorkspace(tui, *wsProto)
	msgs := make(chan tea.Msg, 16)
	go ws.ConsumeEventsForTest(evc, func(msg tea.Msg) { msgs <- msg })

	next := func() workspace.HostThemeEvent {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case msg := <-msgs:
				if ev, ok := msg.(workspace.HostThemeEvent); ok {
					return ev
				}
			case <-deadline:
				require.FailNow(t, "timed out waiting for a HostThemeEvent")
			}
		}
	}
	require.True(t, theme.Equal(next().Theme), "the attach must replay the current host theme")

	_, err = host.SetHostTheme(ctx, wsProto.ID, nil)
	require.NoError(t, err)
	require.Nil(t, next().Theme)

	got, err := host.GetHostTheme(ctx, wsProto.ID)
	require.NoError(t, err)
	require.Nil(t, got.Theme)
}

// sessionToRename creates a session through a client workspace, then
// records usage and a checkpoint cut through the backend, as the agent
// does after a client read the session. proto.Session lacks the cut, so
// only a title-only rename keeps it.
func sessionToRename(t *testing.T, rt *runtimeServer) (*workspace.ClientWorkspace, *client.Client, session.Session) {
	t.Helper()
	cwd := t.TempDir()
	c := rt.newClient(t, cwd)
	wsProto, err := c.CreateWorkspace(t.Context(), proto.Workspace{Path: cwd, DataDir: t.TempDir()})
	require.NoError(t, err)
	ws := workspace.NewClientWorkspace(c, *wsProto)

	created, err := ws.CreateSession(t.Context(), "Old")
	require.NoError(t, err)
	stored, err := rt.srv.Backend().GetSession(t.Context(), wsProto.ID, created.ID)
	require.NoError(t, err)
	stored.Cost = 1.25
	stored.SummaryCutMessageID = "cut"
	stored, err = rt.srv.Backend().SaveSession(t.Context(), wsProto.ID, stored)
	require.NoError(t, err)
	return ws, c, stored
}

func TestClientWorkspace_RenameSessionKeepsOtherFields(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)
	rt.srv.Backend().SetDetachGrace(0)
	ws, _, stored := sessionToRename(t, rt)

	require.NoError(t, ws.RenameSession(t.Context(), stored.ID, "New"))

	got, err := rt.srv.Backend().GetSession(t.Context(), ws.WorkspaceIDForTest(), stored.ID)
	require.NoError(t, err)
	require.Equal(t, "New", got.Title)
	require.InDelta(t, 1.25, got.Cost, 1e-9)
	require.Equal(t, "cut", got.SummaryCutMessageID)

	require.Error(t, ws.RenameSession(t.Context(), "missing", "New"))
}

// withoutTitleRoute answers the title route with http.ServeMux's bare
// 404, as a server that predates the route does.
func withoutTitleRoute(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/title") {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func TestClientWorkspace_RenameSessionFallsBackOnOlderServer(t *testing.T) {
	xdgIsolate(t)
	rt := newWrappedRuntimeServer(t, withoutTitleRoute)
	rt.srv.Backend().SetDetachGrace(0)
	ws, _, stored := sessionToRename(t, rt)

	require.NoError(t, ws.RenameSession(t.Context(), stored.ID, "New"))

	got, err := rt.srv.Backend().GetSession(t.Context(), ws.WorkspaceIDForTest(), stored.ID)
	require.NoError(t, err)
	require.Equal(t, "New", got.Title)
	require.InDelta(t, 1.25, got.Cost, 1e-9)

	require.Error(t, ws.RenameSession(t.Context(), "missing", "New"))
}

// TestClientWorkspace_RenameSessionInGoneWorkspaceIsNotFound checks that a
// gone workspace yields client.ErrNotFound, which starts workspace
// recovery, and no fallback save.
func TestClientWorkspace_RenameSessionInGoneWorkspaceIsNotFound(t *testing.T) {
	xdgIsolate(t)
	var mu sync.Mutex
	var requests []string
	rt := newWrappedRuntimeServer(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			requests = append(requests, r.Method+" "+r.URL.Path)
			mu.Unlock()
			next.ServeHTTP(w, r)
		})
	})
	rt.srv.Backend().SetDetachGrace(0)
	ws, c, stored := sessionToRename(t, rt)
	wsID := ws.WorkspaceIDForTest()
	require.NoError(t, c.DeleteWorkspace(t.Context(), wsID))
	mu.Lock()
	requests = nil
	mu.Unlock()

	err := ws.RenameSession(t.Context(), stored.ID, "New")

	require.ErrorIs(t, err, client.ErrNotFound)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"PUT /v1/workspaces/" + wsID + "/sessions/" + stored.ID + "/title"}, requests)
}

func TestClientWorkspace_RenameSessionRejectsBlankTitles(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)
	rt.srv.Backend().SetDetachGrace(0)
	ws, _, stored := sessionToRename(t, rt)

	for _, title := range []string{"", " \t\n"} {
		err := ws.RenameSession(t.Context(), stored.ID, title)
		require.ErrorContains(t, err, "status code 400: "+session.ErrEmptyTitle.Error(), "title %q", title)
	}

	got, err := rt.srv.Backend().GetSession(t.Context(), ws.WorkspaceIDForTest(), stored.ID)
	require.NoError(t, err)
	require.Equal(t, "Old", got.Title)
}

func TestClientWorkspace_RenameSessionFallbackRejectsBlankTitles(t *testing.T) {
	xdgIsolate(t)
	rt := newWrappedRuntimeServer(t, withoutTitleRoute)
	rt.srv.Backend().SetDetachGrace(0)
	ws, _, stored := sessionToRename(t, rt)

	for _, title := range []string{"", " \t\n"} {
		err := ws.RenameSession(t.Context(), stored.ID, title)
		require.ErrorIs(t, err, session.ErrEmptyTitle, "title %q", title)
	}

	got, err := rt.srv.Backend().GetSession(t.Context(), ws.WorkspaceIDForTest(), stored.ID)
	require.NoError(t, err)
	require.Equal(t, "Old", got.Title)
}
