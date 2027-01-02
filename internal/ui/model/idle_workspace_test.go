package model

import (
	"context"

	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/workspace"
)

// idleWorkspace is a base for fakes, with the methods that refreshes and
// session switches call in passing. Any other method a fake lacks panics: do
// not recover from that, as a recovered nil dereference can corrupt memory on
// some Windows machines. See https://github.com/golang/go/issues/81238.
type idleWorkspace struct{ workspace.Workspace }

func (idleWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo { return nil }

func (idleWorkspace) LSPStopAll(context.Context) {}

func (idleWorkspace) MCPGetStates() map[string]mcp.ClientInfo { return nil }

func (idleWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func (idleWorkspace) ListUserMessages(context.Context, string) ([]message.Message, error) {
	return nil, nil
}

func (idleWorkspace) ListAllUserMessages(context.Context) ([]message.Message, error) {
	return nil, nil
}

func (idleWorkspace) ListSessionActivity(context.Context) (workspace.SessionList, error) {
	return workspace.SessionList{}, nil
}

func (idleWorkspace) SetCurrentSession(context.Context, string) error { return nil }
