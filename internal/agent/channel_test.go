package agent

import (
	"context"
	"testing"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

func TestChannelContextIsScopedToTurn(t *testing.T) {
	t.Parallel()
	channelContext := WithChannel(context.Background(), "signal")
	require.Equal(t, "signal", ChannelFromContext(channelContext))
	require.Empty(t, ChannelFromContext(context.Background()))
}

func TestFilterToolsForChannel(t *testing.T) {
	t.Parallel()
	channelTool := fantasyagent.Tool{
		Name: "send",
		Run: func(context.Context, fantasy.ToolCall) (fantasyagent.Result, error) {
			return fantasyagent.Text("ok"), nil
		},
		Meta: "signal",
	}
	plainTool := textTool("plain", "ok")
	states := map[string]mcp.ClientInfo{"signal": {Channel: true}}

	// A local turn (no channel) keeps all tools, including channel server
	// tools — a TUI user can still ask the agent to send via Signal.
	local := filterToolsForChannel([]fantasyagent.Tool{channelTool, plainTool}, "", states)
	require.Len(t, local, 2)

	// A channel-originated turn only sees the originating channel's tools
	// plus non-channel tools.
	matching := filterToolsForChannel([]fantasyagent.Tool{channelTool, plainTool}, "signal", states)
	require.Len(t, matching, 2)

	// A different channel's turn does not see signal's tools.
	other := filterToolsForChannel([]fantasyagent.Tool{channelTool, plainTool}, "switchboard", states)
	require.Len(t, other, 1)
	require.Equal(t, "plain", other[0].Name)
}

// TestSyncSessionChannelLifecycle covers the full lifecycle of the persisted
// session-channel binding: a channel turn binds the session, a push from a
// different channel rebinds it (newest wins), and a local turn clears it —
// the reaping path for sessions the user takes over.
func TestSyncSessionChannelLifecycle(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	// Release only this test's pooled connection; a global db.ResetPool()
	// here would close the databases of tests still running in parallel.
	t.Cleanup(func() {
		require.NoError(t, db.Release(dataDir))
	})

	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	sessions := session.NewService(db.New(conn), conn)
	c := &coordinator{sessions: sessions}

	created, err := sessions.Create(t.Context(), "channel session")
	require.NoError(t, err)

	// A channel-originated turn binds the session to its channel.
	c.syncSessionChannel(t.Context(), created.ID, "signal")
	got, err := sessions.Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.Equal(t, "signal", got.Channel)

	// A push from another channel rebinds: the newest push wins.
	c.syncSessionChannel(t.Context(), created.ID, "switchboard")
	got, err = sessions.Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.Equal(t, "switchboard", got.Channel)

	// A local turn (no originating channel) clears the binding.
	c.syncSessionChannel(t.Context(), created.ID, "")
	got, err = sessions.Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.Empty(t, got.Channel)

	// A missing session is a no-op, not an error.
	c.syncSessionChannel(t.Context(), "does-not-exist", "signal")
}
