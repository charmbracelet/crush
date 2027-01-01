package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"slices"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Tool = mcp.Tool

// ToolAnnotations are a server's own, untrusted hints about its tool.
type ToolAnnotations = mcp.ToolAnnotations

// ToolResult represents the result of running an MCP tool.
type ToolResult struct {
	Type      string
	Content   string
	Data      []byte
	MediaType string
	IsError   bool
}

// Tools returns all available MCP tools.
func (mgr *Manager) Tools() iter.Seq2[string, []*Tool] {
	return mgr.tools.Seq2()
}

// GetTools returns the tool list for a single MCP server by name, or
// ok=false if the server is not registered.
func (mgr *Manager) GetTools(name string) ([]*Tool, bool) {
	return mgr.tools.Get(name)
}

// RunTool runs an MCP tool with the given input parameters.
func (mgr *Manager) RunTool(ctx context.Context, name, toolName string, input string) (ToolResult, error) {
	var args map[string]any
	if err := json.Unmarshal([]byte(input), &args); err != nil {
		return ToolResult{}, fmt.Errorf("error parsing parameters: %s", err)
	}

	var result *mcp.CallToolResult
	if err := mgr.call(ctx, name, toolName, func(c *ClientSession) (err error) {
		result, err = c.CallTool(ctx, &mcp.CallToolParams{
			Name:      toolName,
			Arguments: args,
		})
		return err
	}); err != nil {
		return ToolResult{}, err
	}

	tr := toolResultFromCall(result)
	// The cap bounds what a server may place in the conversation, so it is
	// applied here rather than inside the fold: translating a reply's content
	// blocks stays a pure function, and only this path knows the data
	// directory that oversized text spills to.
	tr.Content = capResult(tr.Content, mgr.cfg.Config().Options.DataDirectory)
	return tr, nil
}

// RefreshTools gets the updated list of tools from the MCP and updates the
// Manager's registry.
func (mgr *Manager) RefreshTools(ctx context.Context, name string) error {
	return mgr.refresh(ctx, name, "tools", func(c *Counts) *int { return &c.Tools }, func(ctx context.Context, session *ClientSession) (int, error) {
		tools, err := getTools(ctx, session)
		if err != nil {
			return 0, err
		}
		return mgr.updateTools(name, tools), nil
	})
}

func getTools(ctx context.Context, session *ClientSession) ([]*Tool, error) {
	// Always list tools to get the actual available tools.
	// The InitializeResult Capabilities.Tools field may be an empty object {},
	// which is valid per MCP spec, but we still need to call ListTools to discover tools.
	return listAll(func(cursor string) ([]*Tool, string, error) {
		result, err := session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, "", err
		}
		return result.Tools, result.NextCursor, nil
	}, func(t *Tool) string { return t.Name })
}

// maxListPages ends the listing of a server that always has another page.
const maxListPages = 100

// listAll reads every page of a list. The SDK's own iterators never stop if a
// server keeps returning a cursor. Items that a server repeats are dropped,
// since providers reject two tools with one name. If a later page is refused,
// the pages before it are returned.
func listAll[T any](list func(cursor string) (page []*T, next string, err error), key func(*T) string) ([]*T, error) {
	var items []*T
	listed := map[string]bool{}
	cursor := ""
	for pages := range maxListPages {
		page, next, err := list(cursor)
		if refused := (*jsonrpc.Error)(nil); pages > 0 && errors.As(err, &refused) {
			slog.Warn("MCP server refused a further page of a list", "pages", pages, "error", err)
			return items, nil
		}
		if err != nil {
			return nil, err
		}
		for _, item := range page {
			if item != nil && !listed[key(item)] {
				listed[key(item)] = true
				items = append(items, item)
			}
		}
		if next == "" {
			return items, nil
		}
		if next == cursor {
			break
		}
		cursor = next
	}
	slog.Warn("MCP server does not end a list; ignoring further pages", "items", len(items))
	return items, nil
}

// updateTools records a server's tools after allow/deny filtering and returns how many remain.
func (mgr *Manager) updateTools(name string, tools []*Tool) int {
	mcpCfg, ok := mgr.cfg.Config().MCP[name]
	if ok {
		tools = filterTools(mcpCfg, tools)
	}
	if len(tools) == 0 {
		mgr.tools.Del(name)
		return 0
	}
	mgr.tools.Set(name, tools)
	return len(tools)
}

// filterTools filters tools based on enabled_tools (allow list) and
// disabled_tools (deny list) from the MCP config.
func filterTools(mcpCfg config.MCPConfig, tools []*Tool) []*Tool {
	if len(mcpCfg.EnabledTools) > 0 {
		filtered := make([]*Tool, 0, len(mcpCfg.EnabledTools))
		for _, tool := range tools {
			if slices.Contains(mcpCfg.EnabledTools, tool.Name) {
				filtered = append(filtered, tool)
			}
		}
		tools = filtered
	}

	if len(mcpCfg.DisabledTools) > 0 {
		filtered := make([]*Tool, 0, len(tools))
		for _, tool := range tools {
			if !slices.Contains(mcpCfg.DisabledTools, tool.Name) {
				filtered = append(filtered, tool)
			}
		}
		tools = filtered
	}

	return tools
}
