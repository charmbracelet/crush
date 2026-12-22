package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
)

// ListFiles returns up to limit of the project's files and folders: those
// that match query, best first, or all of them in order when it is empty.
func (c *Client) ListFiles(ctx context.Context, id, query string, limit int) ([]string, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/files", id), url.Values{
		"query": []string{query},
		"limit": []string{strconv.Itoa(limit)},
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list files: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to list files: %w", err)
	}
	var files []string
	if err := json.NewDecoder(rsp.Body).Decode(&files); err != nil {
		return nil, fmt.Errorf("failed to decode files: %w", err)
	}
	return files, nil
}
