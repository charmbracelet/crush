package model

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

// isAuthTimeout reports whether an error indicates the OAuth flow was
// cancelled or timed out. The SDK wraps context errors inside its own
// messages (e.g. "authorization cancelled: context canceled"), so we
// check both the error chain and the message text.
func isAuthTimeout(err error) bool {
	if mcp.IsRequestTimeout(err) {
		return false // It was not the sign-in that took too long.
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "context canceled") ||
		strings.Contains(msg, "context deadline exceeded") ||
		strings.Contains(msg, "authorization cancelled")
}

// authenticateMCP runs the OAuth flow for a named MCP server using the
// provided context. The dialog owns the context and cancels it if the
// user closes the dialog.
func (m *UI) authenticateMCP(ctx context.Context, name string) tea.Cmd {
	return func() tea.Msg {
		if err := m.com.Workspace.MCPAuthenticate(ctx, name); err != nil {
			if isAuthTimeout(err) {
				return dialog.ActionMCPAuthErrored{Name: name, Error: fmt.Errorf("authentication timed out")}
			}
			return dialog.ActionMCPAuthErrored{Name: name, Error: err}
		}
		return dialog.ActionMCPAuthComplete{Name: name}
	}
}

// declineMCPAuth lets the calls go on that wait for the user to sign in to
// MCP servers. A later request than the one they were shown is left alone.
func (m *UI) declineMCPAuth(servers []mcp.PendingAuthServer) tea.Cmd {
	return func() tea.Msg {
		for _, server := range servers {
			if err := m.com.Workspace.MCPDeclineAuth(context.Background(), server.Name, server.ID); err != nil {
				slog.Warn("Failed to decline MCP sign-in", "name", server.Name, "error", err)
			}
		}
		return nil
	}
}

// openMCPAuthDialog opens the MCP authentication dialog if any servers
// are pending auth. Servers disabled for this repository or in the
// config are skipped: disabling a server that requires auth must not
// keep asking for authentication. If the dialog is already open, they
// join its queue and it is brought to the front instead.
func (m *UI) openMCPAuthDialog() tea.Cmd {
	pending := m.filterAuthPending(m.com.Workspace.MCPPendingAuth())
	if len(pending) == 0 {
		return nil
	}
	if open, ok := m.dialog.Dialog(dialog.MCPAuthID).(*dialog.MCPAuth); ok {
		open.Add(pending)
		m.dialog.BringToFront(dialog.MCPAuthID)
		return nil
	}
	dlg, cmd := dialog.NewMCPAuth(m.com, pending, m.com.Workspace.MCPAuthURL)
	m.dialog.OpenDialog(dlg)
	return cmd
}

// filterAuthPending drops servers the user disabled from the auth
// prompt. A read failure fails open: better to prompt for a live server
// than to silently hide one.
func (m *UI) filterAuthPending(pending []mcp.PendingAuthServer) []mcp.PendingAuthServer {
	if len(pending) == 0 {
		return pending
	}
	disabled, err := m.com.Workspace.MCPServersDisabled(context.Background())
	if err != nil {
		return pending
	}
	// Enabled overrides turn config-disabled servers back on for this
	// repository, so those still need authentication.
	enabled, err := m.com.Workspace.MCPServersEnabled(context.Background())
	if err != nil {
		return pending
	}
	off := make(map[string]struct{}, len(disabled))
	for _, name := range disabled {
		off[name] = struct{}{}
	}
	for _, name := range enabled {
		delete(off, name)
	}
	filtered := make([]mcp.PendingAuthServer, 0, len(pending))
	for _, server := range pending {
		if _, disabled := off[server.Name]; disabled {
			continue
		}
		filtered = append(filtered, server)
	}
	return filtered
}
