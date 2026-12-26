package workspace_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/server"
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
	s := server.NewServer(nil, "tcp", "127.0.0.1:0")
	hs := clienttest.NewServer(s.Handler())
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
	// down. the event loop is exercised by Subscribe in production;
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

// writePlugin puts a Lua plugin into the project in cwd.
func writePlugin(t *testing.T, cwd, name, source string) {
	t.Helper()
	file := filepath.Join(cwd, ".crush", "plugins", name+".lua")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(source), 0o644))
}

// attach opens the project in cwd for a client that looks at a session, or a
// new one if that is "". What its UI hears goes to the channel.
func (r *runtimeServer) attach(t *testing.T, cwd, sessionID string) (*workspace.ClientWorkspace, string, <-chan tea.Msg) {
	t.Helper()
	c := r.newClient(t, cwd)
	opened, err := c.CreateWorkspace(t.Context(), proto.Workspace{Path: cwd})
	require.NoError(t, err)
	ws := workspace.NewClientWorkspace(c, *opened)
	require.NoError(t, ws.InitCoderAgent(t.Context()))
	if sessionID == "" {
		sess, err := ws.CreateSession(t.Context(), "New Session")
		require.NoError(t, err)
		sessionID = sess.ID
	}
	events, err := c.SubscribeEvents(t.Context(), opened.ID, client.ViewingSession(sessionID))
	require.NoError(t, err)
	heard := make(chan tea.Msg, 1000)
	go ws.ConsumeEventsForTest(events, func(msg tea.Msg) { heard <- msg })
	return ws, sessionID, heard
}

// next waits for the next of a client's events that is a T.
func next[T any](t *testing.T, heard <-chan tea.Msg) T {
	t.Helper()
	timeout := time.After(30 * time.Second)
	for {
		select {
		case msg := <-heard:
			if ev, ok := msg.(pubsub.Event[T]); ok {
				return ev.Payload
			}
		case <-timeout:
			t.Fatalf("there was no %T", *new(T))
		}
	}
}

// echoProvider is a plugin whose model says "re: " and the prompt, or runs a
// command for "bash command".
const echoProvider = `
	crush.config.options.disable_default_providers = true
	crush.provider("echo", { models = { { id = "echo-1" } }, run = function(request, reply)
		if #request.tools == 0 then return "A title" end
		local last = request.messages[#request.messages]
		if last.role == "tool" then return "re: " .. last.tool_result.text end
		if last.text:find("^bash ") then return reply:tool("bash", { command = last.text:sub(6), description = "test" }) end
		return "re: " .. last.text
	end })`

// A prompt that a plugin on the server holds back goes back to the client
// that sent it, and to nobody else.
func TestClientWorkspace_DeniedPrompt(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)
	cwd := t.TempDir()
	writePlugin(t, cwd, "test", echoProvider+`
		crush.on("prompt", function(ev)
			if ev.prompt == "secret" then ev:deny("That has a secret in it.") end
			if ev.prompt == "handled" then ev:deny() end
		end)`)
	sender, id, heard := rt.attach(t, cwd, "")
	watcher, _, seen := rt.attach(t, cwd, id)
	for prompt, reason := range map[string]string{"secret": "That has a secret in it.", "handled": ""} {
		picture := message.Attachment{FileName: "a.png", MimeType: "image/png", Content: []byte("png")}
		require.NoError(t, sender.AgentRun(t.Context(), id, prompt, picture))
		denied := next[notify.RunComplete](t, heard)
		require.NotNil(t, denied.Denied)
		require.Equal(t, prompt, denied.Denied.Prompt)
		require.Equal(t, []message.Attachment{picture}, denied.Denied.Attachments)
		require.Equal(t, reason, denied.Error)
		require.Nil(t, next[notify.RunComplete](t, seen).Denied)
		require.False(t, watcher.AgentIsSessionBusy(id))
	}
	msgs, err := sender.ListMessages(t.Context(), id)
	require.NoError(t, err)
	require.Empty(t, msgs)

	require.NoError(t, sender.AgentRun(t.Context(), id, "fine"))
	complete := next[notify.RunComplete](t, heard)
	require.Equal(t, "re: fine", complete.Text)
	require.Nil(t, complete.Denied)
}

// A server works in several sessions at once. What a plugin does about one of
// them is not to end up in another, and what is about none belongs to the
// session that a client went to last.
func TestClientWorkspace_PluginsKnowTheSession(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)
	cwd := t.TempDir()
	writePlugin(t, cwd, "test", echoProvider+`
		local function count()
			local store = crush.store("session")
			store.calls = (store.calls or 0) + 1
			return store.calls
		end
		crush.on("pre_tool_use:bash", function(ev)
			seen = {
				current = crush.session.current().id,
				busy = crush.agent.busy(),
				messages = #crush.session.messages(),
				renamed = crush.session.rename("Renamed"),
				model = crush.agent.model().model,
				calls = count(),
			}
			ev:allow()
		end)
		crush.on("test.seen", function(ev)
			ev.seen, ev.current, ev.busy, ev.calls = seen, crush.session.current().id, crush.agent.busy(), count()
		end)`)
	first, one, heard := rt.attach(t, cwd, "")
	second, two, _ := rt.attach(t, cwd, "")
	require.NoError(t, first.AgentRun(t.Context(), one, "bash echo tea"))
	require.Contains(t, next[notify.RunComplete](t, heard).Text, "re: tea")

	hosted, err := rt.srv.Backend().GetWorkspace(first.ID())
	require.NoError(t, err)
	ev := hosted.Plugins.Emit(t.Context(), "test.seen", "", lua.Event{})
	require.Equal(t, map[string]any{
		"current": one, "busy": true, "messages": 2.0, "renamed": true, "model": "echo-1", "calls": 1.0,
	}, ev["seen"])
	require.Equal(t, []any{two, false, 1.0}, []any{ev["current"], ev["busy"], ev["calls"]})

	require.NoError(t, second.SetCurrentSession(t.Context(), one))
	ev = hosted.Plugins.Emit(t.Context(), "test.seen", "", lua.Event{})
	require.Equal(t, []any{one, 2.0}, []any{ev["current"], ev["calls"]})
}

// What a plugin on the server tells the user is shown by the clients. The
// plugins start before the first of them is connected. That one of them did
// not load is told to every client, as it would be without a server.
func TestClientWorkspace_PluginNotices(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)
	cwd := t.TempDir()
	writePlugin(t, cwd, "broken", `error("no good")`)
	writePlugin(t, cwd, "test", echoProvider+`
		crush.notify("Loading.")
		crush.on("start", function() crush.notify("Ready.", "success") end)
		crush.on("prompt", function(ev) if ev.plugin then ev:deny("Not from a plugin.") end end)
		crush.on("test.run", function()
			crush.notify("Your turn.", { level = "warn", seconds = 2.5, desktop = true })
			crush.notify("Stay.", { seconds = 1e300 })
			crush.agent.send("on my own")
			error("a mistake", 0)
		end)`)
	failure := lua.Notify{
		Plugin: "broken", Level: lua.LevelError, TTL: 20 * time.Second,
		Text: "Plugin broken did not load, see crush plugin check: broken.lua:1: no good",
	}

	first, id, heard := rt.attach(t, cwd, "")
	require.ElementsMatch(t, []lua.Notify{
		{Plugin: "test", Text: "Loading.", Level: lua.LevelInfo},
		{Plugin: "test", Text: "Ready.", Level: lua.LevelSuccess},
		failure,
	}, []lua.Notify{next[lua.Notify](t, heard), next[lua.Notify](t, heard), next[lua.Notify](t, heard)})
	_, _, seen := rt.attach(t, cwd, id)
	require.Equal(t, failure, next[lua.Notify](t, seen))

	hosted, err := rt.srv.Backend().GetWorkspace(first.ID())
	require.NoError(t, err)
	hosted.Plugins.Emit(t.Context(), "test.run", "", lua.Event{})
	for _, client := range []<-chan tea.Msg{heard, seen} {
		told := make(map[string]lua.Notify)
		for range 4 {
			notice := next[lua.Notify](t, client)
			told[notice.Text] = notice
		}
		require.Equal(t, lua.Notify{
			Plugin: "test", Text: "Your turn.", Level: lua.LevelWarn, TTL: 2500 * time.Millisecond, Desktop: true,
		}, told["Your turn."])
		require.Greater(t, told["Stay."].TTL, 24*time.Hour)
		require.Contains(t, told, "Not from a plugin")
		require.Contains(t, told, "test: the test.run handler failed: a mistake")
	}
}

// The plugins of a client's project run on the server. Its UI hears of what
// they change in the config, once the client knows it too, but not of what
// its own user does.
func TestClientWorkspace_PluginConfigReachesUI(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)

	cwd := t.TempDir()
	writePlugin(t, cwd, "compact", `
		crush.every(0.01, function()
			local go = io.open(crush.cwd .. "/go")
			if go then
				go:close()
				crush.config.options.tui.compact_mode = true
			end
		end)`)

	c := rt.newClient(t, cwd)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	wsProto, err := c.CreateWorkspace(ctx, proto.Workspace{Path: cwd, DataDir: t.TempDir()})
	require.NoError(t, err)
	ws := workspace.NewClientWorkspace(c, *wsProto)
	evc, err := c.SubscribeEvents(ctx, wsProto.ID)
	require.NoError(t, err)
	compact := make(chan bool, 16)
	go ws.ConsumeEventsForTest(evc, func(msg tea.Msg) {
		if _, ok := msg.(pubsub.Event[proto.ConfigChanged]); ok {
			compact <- compactMode(ws.Config())
		}
	})

	require.NoError(t, ws.SetConfigField(config.ScopeGlobal, "options.tui.mouse", true))
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "go"), nil, 0o644))
	select {
	case on := <-compact:
		require.True(t, on)
	case <-time.After(30 * time.Second):
		t.Fatal("the UI did not hear of the plugin's change")
	}
}

// Plugins start with the workspace, so before a client can listen for what
// they change.
func TestClientWorkspace_EarlyPluginConfigReachesUI(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)

	cwd := t.TempDir()
	plugin := filepath.Join(cwd, ".crush", "plugins", "compact.lua")
	require.NoError(t, os.MkdirAll(filepath.Dir(plugin), 0o755))
	require.NoError(t, os.WriteFile(plugin, []byte(`crush.config.options.tui.compact_mode = true`), 0o644))
	c := rt.newClient(t, cwd)
	wsProto, err := c.CreateWorkspace(t.Context(), proto.Workspace{Path: cwd, DataDir: t.TempDir()})
	require.NoError(t, err)

	// The answer can be from before the change.
	wsProto.Config.Options.TUI.CompactMode = false
	ws := workspace.NewClientWorkspace(c, *wsProto)
	t.Cleanup(ws.Shutdown)
	compact := make(chan bool, 16)
	go ws.RunSubscriptionForTest(func(msg tea.Msg) {
		if _, ok := msg.(pubsub.Event[proto.ConfigChanged]); ok {
			compact <- compactMode(ws.Config())
		}
	})
	select {
	case on := <-compact:
		require.True(t, on)
	case <-time.After(30 * time.Second):
		t.Fatal("the UI was not told to look again")
	}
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

	require.NoError(t, c.SetConfigField(ctx, wsProto.ID, config.ScopeGlobal, "options.tui.mouse", true))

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

// TestClientWorkspaceListsTheProjectsFiles checks a client completes the
// files of the server's project wherever it runs itself: a server reached
// over TCP lists them, and one on this machine isn't needed to.
func TestClientWorkspaceListsTheProjectsFiles(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)

	project, elsewhere := t.TempDir(), t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(project, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(project, "docs", "guide.md"), nil, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(elsewhere, "mine.txt"), nil, 0o644))
	t.Chdir(elsewhere)

	remote := rt.newClient(t, project)
	wsProto, err := remote.CreateWorkspace(t.Context(), proto.Workspace{Path: project, DataDir: t.TempDir()})
	require.NoError(t, err)
	// Nothing listens at this address.
	local, err := client.NewClient(project, "unix", filepath.Join(elsewhere, "crush.sock"))
	require.NoError(t, err)

	for _, tc := range []struct {
		client *client.Client
		local  bool
	}{{remote, false}, {local, true}} {
		ws := workspace.NewClientWorkspace(tc.client, *wsProto)
		require.Equal(t, tc.local, ws.HasLocalFiles())
		files, err := ws.ListFiles(t.Context())
		require.NoError(t, err)
		require.Equal(t, []string{"docs/", "docs/guide.md"}, files)
	}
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

// TestClientWorkspace_NewWindowGetsOnlyItsSessionsPrompts checks a window
// that opens while a permission request waits is asked it only when it shows
// the session that raised it.
func TestClientWorkspace_NewWindowGetsOnlyItsSessionsPrompts(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)

	cwd, dataDir := t.TempDir(), t.TempDir()
	first := rt.newClient(t, cwd)
	wsProto, err := first.CreateWorkspace(t.Context(), proto.Workspace{Path: cwd, DataDir: dataDir})
	require.NoError(t, err)
	asking, err := first.CreateSession(t.Context(), wsProto.ID, "asking")
	require.NoError(t, err)
	other, err := first.CreateSession(t.Context(), wsProto.ID, "other")
	require.NoError(t, err)

	hosted, err := rt.srv.Backend().GetWorkspace(wsProto.ID)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() {
		_, _ = hosted.Permissions.Request(ctx, permission.CreatePermissionRequest{
			SessionID: asking.ID, ToolCallID: "call", ToolName: "bash", Action: "execute", Path: cwd,
		})
	}()
	require.Eventually(t, func() bool {
		return len(hosted.Permissions.ActiveRequests()) == 1
	}, 5*time.Second, 5*time.Millisecond)

	for name, tc := range map[string]struct {
		session string
		asked   bool
	}{
		"the asking session": {asking.ID, true},
		"another session":    {other.ID, false},
		"the landing screen": {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			c := rt.newClient(t, cwd)
			joined, err := c.CreateWorkspace(t.Context(), proto.Workspace{Path: cwd, DataDir: dataDir})
			require.NoError(t, err)
			window := workspace.NewClientWorkspace(c, *joined)
			// Refused until the event stream attaches, but remembered for it.
			_ = window.SetCurrentSession(t.Context(), tc.session)

			msgs := make(chan tea.Msg, 100)
			done := make(chan struct{})
			go func() {
				defer close(done)
				window.RunSubscriptionForTest(func(msg tea.Msg) { msgs <- msg })
			}()
			t.Cleanup(func() { window.Shutdown(); <-done })
			require.Eventually(t, func() bool {
				_, reported := rt.srv.Backend().ClientCurrentSession(joined.ID, c.ClientID())
				return reported
			}, 5*time.Second, 5*time.Millisecond)
			// Whatever connecting brought arrives ahead of this.
			hosted.SendEvent(app.UpdateAvailableMsg{LatestVersion: name})

			asked := false
			for {
				select {
				case msg := <-msgs:
					switch msg := msg.(type) {
					case pubsub.Event[permission.PermissionRequest]:
						asked = true
					case app.UpdateAvailableMsg:
						if msg.LatestVersion == name {
							require.Equal(t, tc.asked, asked)
							return
						}
					}
				case <-time.After(10 * time.Second):
					require.FailNow(t, "timed out waiting for the window's events")
				}
			}
		})
	}
}

// TestClientWorkspace_ShellOutputComesAsItRuns runs a '!' command through the
// real server: the window that runs it is told what it prints before it is
// done, and so is every client that views the session.
func TestClientWorkspace_ShellOutputComesAsItRuns(t *testing.T) {
	xdgIsolate(t)
	rt := newRuntimeServer(t)

	cwd := t.TempDir()
	c := rt.newClient(t, cwd)
	joined, err := c.CreateWorkspace(t.Context(), proto.Workspace{Path: cwd, DataDir: t.TempDir()})
	require.NoError(t, err)
	sess, err := c.CreateSession(t.Context(), joined.ID, "shell")
	require.NoError(t, err)
	viewer := rt.newClient(t, cwd)
	_, err = viewer.CreateWorkspace(t.Context(), proto.Workspace{Path: cwd, DataDir: joined.DataDir})
	require.NoError(t, err)
	events, err := viewer.SubscribeEvents(t.Context(), joined.ID, client.ViewingSession(sess.ID))
	require.NoError(t, err)

	window := workspace.NewClientWorkspace(c, *joined)
	done := make(chan struct{})
	go func() {
		defer close(done)
		window.Watch(func(tea.Msg) {})
	}()
	t.Cleanup(func() { window.Shutdown(); <-done })
	require.Eventually(t, func() bool { return window.SetCurrentSession(t.Context(), sess.ID) == nil }, 5*time.Second, 5*time.Millisecond)

	// The command ends only once its first output was seen here.
	seen := filepath.Join(cwd, "seen")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	resp, err := window.AgentRunShellCommand(ctx, sess.ID, "echo one; until [ -e seen ]; do sleep 0.05; done; echo two", 80, func(output string, replace bool) {
		if output == "one" && replace {
			_ = os.WriteFile(seen, nil, 0o600)
		}
	}, false)
	require.NoError(t, err)
	require.Equal(t, "one\ntwo\n", resp.Output)

	// Its message comes after what it replaces.
	progress := false
	for {
		select {
		case ev := <-events:
			switch ev.(type) {
			case pubsub.Event[proto.ShellProgress]:
				progress = true
			case pubsub.Event[proto.Message]:
				require.True(t, progress, "the viewer saw nothing before the result")
				return
			}
		case <-time.After(10 * time.Second):
			require.FailNow(t, "the viewer never got the result")
		}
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
	cleared := next()
	if theme.Equal(cleared.Theme) {
		cleared = next() // The event of the replayed theme was still on its way.
	}
	require.Nil(t, cleared.Theme)

	got, err := host.GetHostTheme(ctx, wsProto.ID)
	require.NoError(t, err)
	require.Nil(t, got.Theme)
}
