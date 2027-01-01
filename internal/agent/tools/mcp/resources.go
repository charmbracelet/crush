package mcp

import (
	"context"
	"errors"
	"iter"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Resource = mcp.Resource

type ResourceContents = mcp.ResourceContents

// Resources returns all available MCP resources.
func (mgr *Manager) Resources() iter.Seq2[string, []*Resource] {
	return mgr.resources.Seq2()
}

// ListResources returns the current resources for an MCP server.
func (mgr *Manager) ListResources(ctx context.Context, name string) ([]*Resource, error) {
	session, err := mgr.getOrRenewClient(ctx, name)
	if err != nil {
		return nil, err
	}

	resources, err := getResources(ctx, session)
	if err != nil {
		return nil, err
	}

	resourceCount := mgr.updateResources(name, resources)
	prev, _ := mgr.states.Get(name)
	prev.Counts.Resources = resourceCount
	mgr.updateState(name, StateConnected, nil, session, prev.Counts)
	return resources, nil
}

// ReadResource reads the contents of a resource from an MCP server.
func (mgr *Manager) ReadResource(ctx context.Context, name, uri string) ([]*ResourceContents, error) {
	session, err := mgr.getOrRenewClient(ctx, name)
	if err != nil {
		return nil, err
	}
	result, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		return nil, err
	}
	return result.Contents, nil
}

// RefreshResources gets the updated list of resources from the MCP and updates the
// Manager's registry.
func (mgr *Manager) RefreshResources(ctx context.Context, name string) error {
	return mgr.refresh(ctx, name, "resources", func(c *Counts) *int { return &c.Resources }, func(ctx context.Context, session *ClientSession) (int, error) {
		resources, err := getResources(ctx, session)
		if err != nil {
			return 0, err
		}
		return mgr.updateResources(name, resources), nil
	})
}

func getResources(ctx context.Context, c *ClientSession) ([]*Resource, error) {
	if c.InitializeResult().Capabilities.Resources == nil {
		return nil, nil
	}
	resources, err := listAll(func(cursor string) ([]*Resource, string, error) {
		result, err := c.ListResources(ctx, &mcp.ListResourcesParams{Cursor: cursor})
		if err != nil {
			return nil, "", err
		}
		return result.Resources, result.NextCursor, nil
	}, func(r *Resource) string { return r.URI })
	if err != nil {
		// Handle "Method not found" errors from MCP servers that don't support resources/list.
		if isMethodNotFoundError(err) {
			slog.Warn("MCP server does not support resources/list", "error", err)
			return nil, nil
		}
		return nil, err
	}
	return resources, nil
}

// isMethodNotFoundError checks if the error is a JSON-RPC "Method not found" error.
func isMethodNotFoundError(err error) bool {
	var rpcErr *jsonrpc.Error
	return errors.As(err, &rpcErr) && rpcErr != nil && rpcErr.Code == jsonrpc.CodeMethodNotFound
}

func (mgr *Manager) updateResources(name string, resources []*Resource) int {
	if len(resources) == 0 {
		mgr.resources.Del(name)
		return 0
	}
	mgr.resources.Set(name, resources)
	return len(resources)
}
