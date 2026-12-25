package backend

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// writePlugin puts a Lua plugin called "test" into the project in cwd.
func writePlugin(t *testing.T, cwd, source string) {
	t.Helper()
	file := filepath.Join(cwd, ".crush", "plugins", "test.lua")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(source), 0o644))
}

// A plugin that starts can do anything, even run a paid turn. So it waits for
// a client that is there for more than the configuration, and hears nothing if
// none comes.
func TestIdlePluginsWaitForAnotherClient(t *testing.T) {
	xdgIsolated(t)
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	for _, joined := range []bool{false, true} {
		cwd := t.TempDir()
		writePlugin(t, cwd, `
			local function note(what)
				local log = assert(io.open(crush.cwd .. "/log.txt", "a"))
				log:write(what, "\n")
				log:close()
			end
			note("loaded")
			crush.on("start", function() note("started") end)
			crush.on("session_end", function() note("ended") end)`)
		b := New(t.Context(), nil, "", func() {})
		idle := protoWS(cwd, "", uuid.NewString())
		idle.IdlePlugins = true
		ws, _, err := b.CreateWorkspace(idle)
		require.NoError(t, err)
		require.False(t, ws.Plugins.Started())

		want := "loaded\n"
		if joined {
			for range 2 {
				same, _, err := b.CreateWorkspace(protoWS(cwd, "", uuid.NewString()))
				require.NoError(t, err)
				require.Equal(t, ws.ID, same.ID)
			}
			want += "started\nended\n"
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		require.NoError(t, b.ShutdownWorkspaces(ctx))
		log, err := os.ReadFile(filepath.Join(cwd, "log.txt"))
		require.NoError(t, err)
		require.Equal(t, want, string(log))
	}
}

// Nobody but the clients can tell the plugins of a server which session its
// user is in.
func TestPluginsFollowTheClients(t *testing.T) {
	xdgIsolated(t)
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	cwd := t.TempDir()
	writePlugin(t, cwd, `
		local seen = {}
		crush.on("session_change", function(ev) table.insert(seen, ev.previous .. ">" .. ev.session) end)
		crush.on("test.seen", function(ev) ev.seen = table.concat(seen, " ") end)`)
	b := New(t.Context(), nil, "", func() {})
	t.Cleanup(func() { drainBackend(t, b) })
	one, two, silent := uuid.NewString(), uuid.NewString(), uuid.NewString()
	ws, _, err := b.CreateWorkspace(protoWS(cwd, "", one))
	require.NoError(t, err)
	for _, client := range []string{one, two, silent} {
		require.NoError(t, b.AttachClient(ws.ID, client))
		t.Cleanup(func() { b.DetachClient(ws.ID, client) })
	}
	view := func(client, session string) {
		t.Helper()
		require.NoError(t, b.SetCurrentSession(t.Context(), ws.ID, client, session))
	}

	require.NoError(t, b.SetCurrentSessionOnAttach(ws.ID, one, "a"))
	view(two, "b")
	view(one, "a") // where it is already
	require.Equal(t, "b", ws.Plugins.Session())
	view(two, "")
	require.Equal(t, "b", ws.Plugins.Session(), "the landing screen is no place for a prompt")

	// Of a client that never says where it is, only its prompts tell.
	ws.AgentCoordinator = newBlockingCoordinator()
	close(ws.AgentCoordinator.(*blockingCoordinator).release)
	send := func(client, session, prompt string) error {
		return b.SendMessage(ws.ID, proto.AgentMessage{ClientID: client, SessionID: session, Prompt: prompt})
	}
	require.NoError(t, send(silent, "c", "hi"))
	require.Equal(t, "c", ws.Plugins.Session())
	require.NoError(t, send(one, "a", "hi"))
	require.Error(t, send(silent, "d", ""), "an empty prompt")
	require.NoError(t, b.dispatchRun(ws, proto.AgentMessage{SessionID: "d", Prompt: "hi"}, "webhook"))
	require.Equal(t, "c", ws.Plugins.Session())

	ev := ws.Plugins.Emit(t.Context(), "test.seen", "", lua.Event{})
	require.Equal(t, ">a a>b b>c", ev["seen"])
}
