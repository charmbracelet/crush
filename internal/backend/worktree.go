package backend

import (
	"context"
	"errors"

	"github.com/charmbracelet/crush/internal/gitutil"
	"github.com/charmbracelet/crush/internal/proto"
)

// ListWorktrees lists the workspace repository's Git worktrees.
func (b *Backend) ListWorktrees(ctx context.Context, workspaceID string) ([]proto.Worktree, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	if ws.Worktrees == nil {
		return nil, errors.New("worktrees are not available")
	}
	entries, err := ws.Worktrees.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]proto.Worktree, len(entries))
	for i, entry := range entries {
		out[i] = worktreeToProto(entry)
	}
	return out, nil
}

// CreateWorktree creates a worktree for a branch name and returns its
// directory.
func (b *Backend) CreateWorktree(ctx context.Context, workspaceID, name string) (string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return "", err
	}
	if ws.Worktrees == nil {
		return "", errors.New("worktrees are not available")
	}
	return ws.Worktrees.Create(ctx, name)
}

// RemoveWorktree removes a worktree and its inventory row.
func (b *Backend) RemoveWorktree(ctx context.Context, workspaceID, directory string, force bool) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if ws.Worktrees == nil {
		return errors.New("worktrees are not available")
	}
	return ws.Worktrees.Remove(ctx, directory, force)
}

// worktreeToProto converts a Git worktree entry to its wire form.
func worktreeToProto(entry gitutil.Worktree) proto.Worktree {
	return proto.Worktree{
		Path:     entry.Path,
		HEAD:     entry.HEAD,
		Branch:   entry.Branch,
		Bare:     entry.Bare,
		Detached: entry.Detached,
		Locked:   entry.Locked,
		Prunable: entry.Prunable,
		Main:     entry.Main,
	}
}
