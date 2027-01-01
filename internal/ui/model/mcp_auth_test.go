package model

import (
	"context"
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

// signInWorkspace has an MCP server that asks for more access.
type signInWorkspace struct {
	countingWorkspace
	signInErr error
	declined  []string // IDs.
}

func (w *signInWorkspace) MCPAuthenticate(context.Context, string) error { return w.signInErr }

func (w *signInWorkspace) MCPDeclineAuth(_ context.Context, _, id string) error {
	w.declined = append(w.declined, id)
	return nil
}

// asks has the server ask under id, as [UI] learns from an event.
func (w *signInWorkspace) asks(m *UI, id string) {
	w.mcpStates = map[string]mcp.ClientInfo{"srv": {Name: "srv", State: mcp.StateNeedsAuth, SignInID: id}}
	w.mcpPendingAuth = []mcp.PendingAuthServer{{ID: id, Name: "srv", URL: "https://example.com/mcp", Scopes: []string{"scope-of-" + id}}}
	runCmds(m, m.requestMCPRefresh())
}

// pump runs cmd and what follows from the sign-in, as the program would.
func pump(m *UI, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			pump(m, c)
		}
	case dialog.ActionMCPAuthStarted, dialog.ActionMCPAuthErrored, dialog.ActionMCPAuthComplete, mcpStateChangedMsg:
		_, next := m.Update(msg)
		pump(m, next)
	}
}

func dialogText(t *testing.T, m *UI) string {
	t.Helper()
	require.True(t, m.dialog.ContainsDialog(dialog.MCPAuthID))
	scr := uv.NewScreenBuffer(140, 45)
	m.dialog.Draw(scr, scr.Bounds())
	return scr.String()
}

var (
	pressEnter = tea.KeyPressMsg{Code: tea.KeyEnter}
	pressEsc   = tea.KeyPressMsg{Code: tea.KeyEscape}
)

// An editor asks the user, then leaves the request to the TUI. The TUI waits
// for it meanwhile, and asks itself after.
func TestMCPAuthTakesOverFromAnotherClient(t *testing.T) {
	pinTTLs(t)
	start := func() (*signInWorkspace, *UI) {
		ws := &signInWorkspace{countingWorkspace: countingWorkspace{ready: true}}
		m := newBusyUI(ws)
		warmCaches(m, false)
		ws.asks(m, "1")
		ws.signInErr = fmt.Errorf("mcp 'srv' already has %w", mcp.ErrAuthInProgress)
		pump(m, m.handleDialogMsg(pressEnter))
		text := dialogText(t, m)
		require.Contains(t, text, "signing in elsewhere")
		require.NotContains(t, text, "failed")
		ws.asks(m, "1")
		require.Contains(t, dialogText(t, m), "signing in elsewhere", "it goes on")
		return ws, m
	}

	t.Run("while it waits", func(t *testing.T) {
		ws, m := start()
		ws.asks(m, "2")
		require.Contains(t, dialogText(t, m), "scope-of-2")
		ws.signInErr = nil
		pump(m, m.handleDialogMsg(pressEnter))
		require.NotContains(t, dialogText(t, m), "elsewhere")
	})
	t.Run("after it was closed", func(t *testing.T) {
		ws, m := start()
		pump(m, m.handleDialogMsg(pressEsc))
		require.False(t, m.dialog.ContainsDialog(dialog.MCPAuthID))
		require.Empty(t, ws.declined, "someone else is signing in")
		ws.asks(m, "1")
		require.False(t, m.dialog.ContainsDialog(dialog.MCPAuthID))
		ws.asks(m, "2")
		require.Contains(t, dialogText(t, m), "scope-of-2")
	})
	t.Run("the other client signed in", func(t *testing.T) {
		ws, m := start()
		ws.mcpStates = map[string]mcp.ClientInfo{"srv": {Name: "srv", State: mcp.StateConnected}}
		runCmds(m, m.requestMCPRefresh())
		require.False(t, m.dialog.ContainsDialog(dialog.MCPAuthID))
	})
	t.Run("released before the TUI heard of it", func(t *testing.T) {
		ws := &signInWorkspace{countingWorkspace: countingWorkspace{ready: true}}
		m := newBusyUI(ws)
		warmCaches(m, false)
		ws.asks(m, "1")
		m.handleDialogMsg(pressEnter)
		ws.asks(m, "2")
		_, cmd := m.Update(dialog.ActionMCPAuthErrored{Name: "srv", Error: mcp.ErrAuthInProgress})
		pump(m, cmd)
		require.Contains(t, dialogText(t, m), "scope-of-2")
	})
}

// The user declines what the dialog shows, not what was asked since.
func TestMCPAuthDeclinesWhatItShows(t *testing.T) {
	pinTTLs(t)
	ws := &signInWorkspace{countingWorkspace: countingWorkspace{ready: true}}
	m := newBusyUI(ws)
	warmCaches(m, false)
	ws.asks(m, "1")
	pump(m, m.handleDialogMsg(pressEsc))
	require.Equal(t, []string{"1"}, ws.declined)
	require.False(t, m.dialog.ContainsDialog(dialog.MCPAuthID))
}
