package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/charmbracelet/crush/internal/proto"
)

// ListWorktrees lists the workspace repository's Git worktrees.
func (c *Client) ListWorktrees(ctx context.Context, id string) ([]proto.Worktree, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/worktrees", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list worktrees: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to list worktrees: status code %d", rsp.StatusCode)
	}
	var entries []proto.Worktree
	if err := json.NewDecoder(rsp.Body).Decode(&entries); err != nil {
		return nil, fmt.Errorf("failed to decode worktrees: %w", err)
	}
	return entries, nil
}

// CreateWorktree creates a worktree for a branch name and returns its
// directory.
func (c *Client) CreateWorktree(ctx context.Context, id, name string) (string, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/worktrees", id), nil, jsonBody(proto.WorktreeCreateRequest{Name: name}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return "", fmt.Errorf("failed to create worktree: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("failed to create worktree: status code %d", rsp.StatusCode)
	}
	var out proto.WorktreeCreateResponse
	if err := json.NewDecoder(rsp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("failed to decode worktree response: %w", err)
	}
	return out.Directory, nil
}

// RemoveWorktree removes a worktree.
func (c *Client) RemoveWorktree(ctx context.Context, id, directory string, force bool) error {
	query := url.Values{"path": {directory}}
	if force {
		query.Set("force", "true")
	}
	rsp, err := c.delete(ctx, fmt.Sprintf("/workspaces/%s/worktrees", id), query, nil)
	if err != nil {
		return fmt.Errorf("failed to remove worktree: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to remove worktree: status code %d", rsp.StatusCode)
	}
	return nil
}
