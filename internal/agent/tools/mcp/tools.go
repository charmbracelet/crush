package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"iter"
	"log/slog"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Tool = mcp.Tool

// ToolResult represents the result of running an MCP tool.
type ToolResult struct {
	Type      string
	Content   string
	Data      []byte
	MediaType string
}

var allTools = csync.NewMap[string, []*Tool]()

// Tools returns all available MCP tools, keyed by server name. When several
// workspaces declare the same server, the first registration wins; use
// ToolsFor for a workspace-scoped view.
func Tools() iter.Seq2[string, []*Tool] {
	return nameKeyedTools()
}

// ToolsFor returns the tools registered for one workspace's servers, keyed by
// server name.
func ToolsFor(cfg *config.ConfigStore) iter.Seq2[string, []*Tool] {
	workspace := workspaceOf(cfg)
	return func(yield func(string, []*Tool) bool) {
		for key, tools := range allTools.Seq2() {
			w, name := splitClientKey(key)
			if w != workspace {
				continue
			}
			if !yield(name, tools) {
				return
			}
		}
	}
}

// nameKeyedTools iterates the tool registry with client keys collapsed back to
// server names.
func nameKeyedTools() iter.Seq2[string, []*Tool] {
	return func(yield func(string, []*Tool) bool) {
		seen := map[string]struct{}{}
		for key, tools := range allTools.Seq2() {
			_, name := splitClientKey(key)
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			if !yield(name, tools) {
				return
			}
		}
	}
}

// GetTools returns the tool list for a single MCP server by name, or
// ok=false if the server is not registered.
func GetTools(name string) ([]*Tool, bool) {
	return allTools.Get(name)
}

// GetToolsFor returns one workspace's tool list for a named MCP server.
func GetToolsFor(cfg *config.ConfigStore, name string) ([]*Tool, bool) {
	return allTools.Get(clientKey(workspaceOf(cfg), name))
}

// RunTool runs an MCP tool with the given input parameters.
func RunTool(ctx context.Context, cfg *config.ConfigStore, name, toolName string, input string) (ToolResult, error) {
	var args map[string]any
	if err := json.Unmarshal([]byte(input), &args); err != nil {
		return ToolResult{}, fmt.Errorf("error parsing parameters: %s", err)
	}

	c, err := getOrRenewClient(ctx, cfg, name)
	if err != nil {
		return ToolResult{}, err
	}
	result, err := c.CallTool(ctx, &mcp.CallToolParams{
		Name:      toolName,
		Arguments: args,
	})
	if err != nil {
		return ToolResult{}, err
	}

	tr := toolResultFromCall(result)
	// The cap bounds what a server may place in the conversation, so it is
	// applied here rather than inside the fold: translating a reply's content
	// blocks stays a pure function, and only this path knows the data
	// directory that oversized text spills to.
	tr.Content = capResult(tr.Content, cfg.Config().Options.DataDirectory)
	return tr, nil
}

// toolResultFromCall folds the content blocks of an MCP reply into the one
// result Crush carries, keeping at most one image and one audio payload.
func toolResultFromCall(result *mcp.CallToolResult) ToolResult {
	if len(result.Content) == 0 {
		return ToolResult{Type: "text", Content: ""}
	}

	var textParts []string
	var image, audio mediaPayload
	for _, v := range result.Content {
		switch content := v.(type) {
		case *mcp.TextContent:
			textParts = append(textParts, content.Text)
		case *mcp.ImageContent:
			image.offer(content.Data, content.MIMEType)
		case *mcp.AudioContent:
			audio.offer(content.Data, content.MIMEType)
		default:
			textParts = append(textParts, fmt.Sprintf("%v", v))
		}
	}
	textContent := strings.Join(textParts, "\n")

	switch {
	case image.seen && (len(image.data) > 0 || !audio.seen):
		return ToolResult{Type: "image", Content: textContent, Data: image.data, MediaType: image.mimeType}
	case audio.seen:
		return ToolResult{Type: "media", Content: textContent, Data: audio.data, MediaType: audio.mimeType}
	default:
		return ToolResult{Type: "text", Content: textContent}
	}
}

// mediaPayload keeps the first non-empty payload offered, or the first one
// if they are all empty, decoded to raw bytes.
type mediaPayload struct {
	data     []byte
	mimeType string
	seen     bool
}

func (m *mediaPayload) offer(data []byte, mimeType string) {
	if m.seen && len(m.data) > 0 {
		return
	}
	*m = mediaPayload{data: ensureRawBytes(data), mimeType: mimeType, seen: true}
}

// RefreshTools gets the updated list of tools from the MCP and updates the
// global state.
func RefreshTools(ctx context.Context, cfg *config.ConfigStore, name string) {
	key := clientKey(workspaceOf(cfg), name)
	// Serialize with session renewal so the registered session can't be
	// swapped between the Get and the state update below — a stale error
	// transition would otherwise tear down the healthy replacement.
	mu := renewLock(key)
	mu.Lock()
	defer mu.Unlock()

	session, ok := sessions.Get(key)
	if !ok {
		slog.Warn("Refresh tools: no session", "name", name)
		return
	}

	tools, err := getTools(ctx, session)
	if err != nil {
		updateState(key, StateError, err, session, Counts{})
		return
	}

	toolCount := updateTools(cfg, name, tools)

	prev, _ := states.Get(key)
	prev.Counts.Tools = toolCount
	updateState(key, StateConnected, nil, session, prev.Counts)
}

// registerSessionTools lists the tools a live session exposes and writes them
// into the shared registry, returning the number registered after any
// configured allow/deny filtering. It is the single seam through which a
// (re)connected session's tools enter the registry, so both the initial
// connect and a lazy renew repopulate the tool list the agent sends to the LLM
// instead of leaving it empty.
func registerSessionTools(ctx context.Context, cfg *config.ConfigStore, name string, sess *ClientSession) (int, error) {
	tools, err := getTools(ctx, sess)
	if err != nil {
		return 0, err
	}
	return updateTools(cfg, name, tools), nil
}

func getTools(ctx context.Context, session *ClientSession) ([]*Tool, error) {
	// Always call ListTools to get the actual available tools.
	// The InitializeResult Capabilities.Tools field may be an empty object {},
	// which is valid per MCP spec, but we still need to call ListTools to discover tools.
	result, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		return nil, err
	}
	return result.Tools, nil
}

func updateTools(cfg *config.ConfigStore, name string, tools []*Tool) int {
	key := clientKey(workspaceOf(cfg), name)
	mcpCfg, ok := cfg.Config().MCP[name]
	if ok {
		tools = filterTools(mcpCfg, tools)
	}
	if len(tools) == 0 {
		allTools.Del(key)
		return 0
	}
	allTools.Set(key, tools)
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

// ensureRawBytes normalizes MCP media data into raw binary bytes.
//
// The MCP Go SDK's json.Unmarshal normally base64-decodes
// ImageContent.Data into raw bytes automatically. However, some MCP
// transports (notably Docker over stdio) can deliver data in
// unexpected formats. This function handles both cases:
//
//   - If data looks like a valid base64 string (ASCII-only, decodable)
//     it is decoded and the raw bytes are returned.
//   - If data is already raw binary (contains bytes > 127) it is
//     returned as-is.
func ensureRawBytes(data []byte) []byte {
	if len(data) == 0 {
		return data
	}

	normalized := normalizeBase64Input(data)
	if decoded, ok := decodeBase64(normalized); ok {
		return decoded
	}

	// Already raw binary — return unchanged.
	return data
}

func normalizeBase64Input(data []byte) []byte {
	normalized := strings.Join(strings.Fields(string(data)), "")
	return []byte(normalized)
}

func decodeBase64(data []byte) ([]byte, bool) {
	if len(data) == 0 {
		return data, true
	}

	for _, b := range data {
		if b > 127 {
			return nil, false
		}
	}

	s := string(data)
	decoded, err := base64.StdEncoding.DecodeString(s)
	if err == nil {
		return decoded, true
	}
	decoded, err = base64.RawStdEncoding.DecodeString(s)
	if err == nil {
		return decoded, true
	}
	return nil, false
}

// capResult bounds the text a server is allowed to place in the conversation.
//
// MCP servers are third-party, and nothing about their output size is ours to
// assume: one result can be hundreds of kilobytes, and because tool results are
// never rewritten it then rides along in every later request. The full text is
// spilled into the data directory with a pointer left in its place, which is
// the same bargain command output already strikes, so the data is deferred
// rather than destroyed.
func capResult(text, spillDir string) string {
	if text == "" {
		return text
	}
	return shell.TruncateForPersist(text, spillDir)
}
