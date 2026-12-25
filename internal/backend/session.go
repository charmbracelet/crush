package backend

import (
	"context"
	"errors"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/goal"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/session"
)

// CreateSession creates a new session in the given workspace.
func (b *Backend) CreateSession(ctx context.Context, workspaceID, title string) (session.Session, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return session.Session{}, err
	}

	return ws.CreateSession(ctx, title)
}

// GetSession retrieves a session by workspace and session ID.
func (b *Backend) GetSession(ctx context.Context, workspaceID, sessionID string) (session.Session, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return session.Session{}, err
	}

	return ws.Sessions.Get(ctx, sessionID)
}

// requireSession fails with [session.ErrNotFound] unless the workspace has the
// session.
func (w *Workspace) requireSession(ctx context.Context, sessionID string) error {
	_, err := w.Sessions.Get(ctx, sessionID)
	return err
}

// ListSessions returns all sessions in the given workspace.
func (b *Backend) ListSessions(ctx context.Context, workspaceID string) ([]session.Session, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return ws.Sessions.List(ctx)
}

// GetAgentSession returns session metadata with the agent's busy
// status.
func (b *Backend) GetAgentSession(ctx context.Context, workspaceID, sessionID string) (proto.AgentSession, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return proto.AgentSession{}, err
	}

	se, err := ws.Sessions.Get(ctx, sessionID)
	if err != nil {
		return proto.AgentSession{}, err
	}

	var (
		isSessionBusy bool
		model         agent.Model
	)
	if coord := ws.Coordinator(); coord != nil {
		isSessionBusy = coord.IsSessionBusy(sessionID)
		// A model that fails to build is reported as unknown, not as an
		// error, so the busy state still reads.
		model, _ = coord.SessionModel(ctx, sessionID)
	}

	return proto.AgentSession{
		Session: proto.Session{
			ID:    se.ID,
			Title: se.Title,
		},
		IsBusy:   isSessionBusy,
		Model:    model.CatwalkCfg,
		ModelCfg: model.ModelCfg,
	}, nil
}

// ListSessionMessages returns all messages for a session.
func (b *Backend) ListSessionMessages(ctx context.Context, workspaceID, sessionID string) ([]message.Message, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	if err := ws.requireSession(ctx, sessionID); err != nil {
		return nil, err
	}

	// Every remote client reads through here, so this is where interrupted
	// calls get settled for them.
	if coord := ws.Coordinator(); coord != nil {
		return coord.ListSettledMessages(ctx, sessionID)
	}
	// Drain debounced updates so clients observe the latest in-memory state.
	if err := ws.Messages.FlushAll(ctx); err != nil {
		return nil, err
	}
	return ws.Messages.List(ctx, sessionID)
}

// ListSessionHistory returns the history items for a session.
func (b *Backend) ListSessionHistory(ctx context.Context, workspaceID, sessionID string) ([]history.File, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	if err := ws.requireSession(ctx, sessionID); err != nil {
		return nil, err
	}

	return ws.History.ListBySession(ctx, sessionID)
}

// RenameSession sets only the title of a session in the given workspace.
func (b *Backend) RenameSession(ctx context.Context, workspaceID, sessionID, title string) (session.Session, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return session.Session{}, err
	}
	return ws.Sessions.Rename(ctx, sessionID, title)
}

// MCPServersDisabled returns the MCP servers disabled for the given
// workspace's repository.
func (b *Backend) MCPServersDisabled(ctx context.Context, workspaceID string) ([]string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return ws.Sessions.MCPDisabledServers(ctx)
}

// MCPServersEnabled returns the MCP servers with a repository-scoped
// enabled override (config-disabled servers the user enabled here).
func (b *Backend) MCPServersEnabled(ctx context.Context, workspaceID string) ([]string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return ws.Sessions.MCPServersEnabled(ctx)
}

// SetMCPServerDisabled toggles a repository-scoped MCP override for the
// given workspace and applies it to the running client.
func (b *Backend) SetMCPServerDisabled(ctx context.Context, workspaceID, name string, disabled bool) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	if err := ws.Sessions.SetMCPServerDisabled(ctx, name, disabled); err != nil {
		return err
	}
	return ws.MCPManager.SetLocalDisabled(ctx, name, disabled)
}

// SetMCPServerConfigDisabled toggles an MCP server's disabled flag in the
// global config and applies the change to the running client.
func (b *Backend) SetMCPServerConfigDisabled(ctx context.Context, workspaceID, name string, disabled bool) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	override, err := session.HasMCPOverride(ctx, ws.Sessions, name)
	if err != nil {
		return err
	}
	if err := ws.MCPManager.SetConfigDisabled(ctx, config.ScopeGlobal, name, disabled, override); err != nil {
		return err
	}
	announceConfigChanged(ws)
	return nil
}

// SkillsDisabled returns the skills disabled for the given workspace's
// repository.
func (b *Backend) SkillsDisabled(ctx context.Context, workspaceID string) ([]string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return ws.Sessions.SkillsDisabled(ctx)
}

// SetSkillDisabled toggles a repository-scoped skill override for the
// given workspace.
func (b *Backend) SetSkillDisabled(ctx context.Context, workspaceID, name string, disabled bool) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	if err := ws.Sessions.SetSkillDisabled(ctx, name, disabled, ws.Cfg.SkillConfigDisabled(name)); err != nil {
		return err
	}
	return ws.RefreshSkills(ctx)
}

// SkillsEnabled returns the skills with a repository-scoped enabled
// override for the given workspace's repository.
func (b *Backend) SkillsEnabled(ctx context.Context, workspaceID string) ([]string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return ws.Sessions.SkillsEnabled(ctx)
}

// SetSkillConfigDisabled toggles a skill's disabled flag in the global
// config's options.disabled_skills list.
func (b *Backend) SetSkillConfigDisabled(ctx context.Context, workspaceID, name string, disabled bool) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	if err := ws.Cfg.SetSkillDisabledConfig(config.ScopeGlobal, name, disabled); err != nil {
		return err
	}
	announceConfigChanged(ws)
	return ws.RefreshSkills(ctx)
}

// StartMCPServer starts the named MCP server for the given workspace even
// when its config entry is disabled. Runtime-only.
func (b *Backend) StartMCPServer(ctx context.Context, workspaceID, name string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	return ws.MCPManager.InitializeSingleForced(ctx, name)
}

// DeleteSession deletes a session from the given workspace, stopping its
// run and ending the terminals the server hosts for it first.
func (b *Backend) DeleteSession(ctx context.Context, workspaceID, sessionID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	if err := ws.DeleteSession(ctx, sessionID); err != nil {
		return err
	}
	ws.forgetDroppedTerminals()
	return nil
}

// ListUserMessages returns user-role messages for a session.
func (b *Backend) ListUserMessages(ctx context.Context, workspaceID, sessionID string) ([]message.Message, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	if err := ws.requireSession(ctx, sessionID); err != nil {
		return nil, err
	}

	return ws.Messages.ListUserMessages(ctx, sessionID)
}

// ListAllUserMessages returns all user-role messages across sessions.
func (b *Backend) ListAllUserMessages(ctx context.Context, workspaceID string) ([]message.Message, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return ws.Messages.ListAllUserMessages(ctx)
}

// SessionGoal runs goal operations on the workspace that owns the session.
func (b *Backend) SessionGoal(ctx context.Context, id, sid string, req proto.GoalRequest) (*goal.Goal, error) {
	ws, err := b.GetWorkspace(id)
	if err != nil {
		return nil, err
	}
	if err := ws.requireSession(ctx, sid); err != nil {
		return nil, err
	}
	if req.Action == "get" {
		return ws.GoalService.Get(ctx, sid)
	}
	coord := ws.Coordinator()
	if coord == nil || coord.GoalRuntime() == nil {
		return nil, errors.New("goal agent is not ready")
	}
	runtime := coord.GoalRuntime()
	var g *goal.Goal
	switch req.Action {
	case "set":
		return runtime.Set(ctx, sid, req.Objective)
	case "edit":
		return runtime.Edit(ctx, sid, req.GoalID, req.Objective, req.Resume)
	case "resume":
		return runtime.Resume(ctx, sid)
	case "start":
		runtime.TryContinueGoal(sid)
		return ws.GoalService.Get(ctx, sid)
	case "pause":
		g, err = runtime.Pause(ctx, sid)
	case "clear":
		g, err = runtime.Clear(ctx, sid, req.GoalID)
	default:
		return nil, errors.New("unknown goal action")
	}
	if err == nil && g != nil {
		coord.Cancel(sid)
	}
	return g, err
}
