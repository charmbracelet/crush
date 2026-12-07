package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// GitBranch returns the current Git branch of dir, or of the workspace's
// base directory when dir is empty, as reported by the server. It returns
// an empty string when the directory is not a Git repository or HEAD is
// detached.
func (c *Client) GitBranch(ctx context.Context, id, dir string) (string, error) {
	var query url.Values
	if dir != "" {
		query = url.Values{"dir": {dir}}
	}
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/git/branch", id), query, nil)
	if err != nil {
		return "", fmt.Errorf("failed to get git branch: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("failed to get git branch: status code %d", rsp.StatusCode)
	}
	var result struct {
		Branch string `json:"branch"`
	}
	if err := json.NewDecoder(rsp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("failed to decode git branch response: %w", err)
	}
	return result.Branch, nil
}
