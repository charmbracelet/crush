package backend

import (
	"context"

	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
)

// GrantPermission grants, denies, or persistently grants a permission
// request. The returned bool reports whether this call resolved the
// pending request (true) or found it already resolved by a previous
// caller (false). A false return is not an error.
func (b *Backend) GrantPermission(workspaceID string, req proto.PermissionGrant) (bool, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false, err
	}

	perm := permission.PermissionRequest{
		ID:          req.Permission.ID,
		SessionID:   req.Permission.SessionID,
		ToolCallID:  req.Permission.ToolCallID,
		ToolName:    req.Permission.ToolName,
		Description: req.Permission.Description,
		Action:      req.Permission.Action,
		Params:      req.Permission.Params,
		Path:        req.Permission.Path,
		Danger:      req.Permission.Danger,
	}

	switch req.Action {
	case proto.PermissionAllow:
		return ws.Permissions.Grant(perm), nil
	case proto.PermissionAllowForSession:
		return ws.Permissions.GrantPersistent(perm), nil
	case proto.PermissionDeny:
		return ws.Permissions.Deny(perm), nil
	default:
		return false, ErrInvalidPermissionAction
	}
}

// AutoApproveSession grants the future permission requests of an existing
// session. See [permission.Service] for the ones it refuses.
func (b *Backend) AutoApproveSession(ctx context.Context, workspaceID, sessionID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	if _, err := ws.Sessions.Get(ctx, sessionID); err != nil {
		return err
	}

	ws.Permissions.AutoApproveSession(sessionID)
	return nil
}

// SetPermissionMode sets the permission mode for a workspace.
//
// Only the permission service is updated; the config override is left
// holding the startup flag on purpose. The override is a seed that
// app.New reads once at construction, so writing it here would have no
// effect. Leaving the service as the single writable source of truth is
// what keeps the enforced mode and the mode reported to clients from
// drifting apart.
func (b *Backend) SetPermissionMode(workspaceID string, mode permission.PermissionMode) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	ws.Permissions.SetPermissionMode(mode)
	return nil
}

// PendingPrompts names the permission requests and question batches of the
// workspace still waiting for an answer, so a client that heard of one late
// can tell whether it is still open.
func (b *Backend) PendingPrompts(workspaceID string) (proto.PendingPrompts, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return proto.PendingPrompts{}, err
	}
	pending := proto.PendingPrompts{Permissions: []string{}, Questions: []string{}}
	if ws.Permissions != nil {
		for _, req := range ws.Permissions.ActiveRequests() {
			pending.Permissions = append(pending.Permissions, req.ID)
		}
	}
	if ws.Questions != nil {
		for _, req := range ws.Questions.Pending() {
			pending.Questions = append(pending.Questions, req.ID)
		}
	}
	return pending, nil
}
