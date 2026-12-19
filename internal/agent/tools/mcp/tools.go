package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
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

	c, err := mgr.getOrRenewClient(ctx, name)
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
	tr.Content = capResult(tr.Content, mgr.cfg.Config().Options.DataDirectory)
	return tr, nil
}

// toolResultFromCall folds the content blocks of an MCP reply into the one
// result Crush carries, keeping at most one image and one audio payload.
func toolResultFromCall(result *mcp.CallToolResult) ToolResult {
	if len(result.Content) == 0 {
		return ToolResult{Type: "text", IsError: result.IsError}
	}

	return contentToResult(result.Content)
}

// contentToResult collapses the content blocks of a tool result into the
// single text or media payload that a tool response can carry.
func contentToResult(contents []mcp.Content) ToolResult {
	var textParts []string
	var image, audio mediaPayload
	for _, v := range contents {
		switch content := v.(type) {
		case *mcp.TextContent:
			textParts = append(textParts, content.Text)
		case *mcp.ImageContent:
			image.offer(content.Data, content.MIMEType)
		case *mcp.AudioContent:
			audio.offer(content.Data, content.MIMEType)
		case *mcp.ResourceLink:
			if content.Name != "" && content.Name != content.URI {
				textParts = append(textParts, fmt.Sprintf("[resource link: %s (%s)]", content.Name, content.URI))
			} else {
				textParts = append(textParts, fmt.Sprintf("[resource link: %s]", content.URI))
			}
		case *mcp.EmbeddedResource:
			res := content.Resource
			switch {
			case res == nil:
				textParts = append(textParts, "[empty resource]")
			case res.Text != "":
				textParts = append(textParts, res.Text)
			case res.Blob != nil && strings.HasPrefix(res.MIMEType, "image/"):
				image.offer(res.Blob, res.MIMEType)
			case res.Blob != nil && strings.HasPrefix(res.MIMEType, "audio/"):
				audio.offer(res.Blob, res.MIMEType)
			default:
				textParts = append(textParts, describeResource(res.URI, res.MIMEType, len(res.Blob)))
			}
		default:
			// The SDK gains content types over time, and %v on an unhandled
			// one stringifies a pointer into an unusable address.
			textParts = append(textParts, fmt.Sprintf("[unsupported content: %T]", v))
		}
	}
	textContent := strings.Join(textParts, "\n")

	switch {
	case image.seen && (len(image.data) > 0 || !audio.seen):
		return ToolResult{Type: "image", Content: textContent, Data: image.data, MediaType: image.mimeType, IsError: result.IsError}
	case audio.seen:
		return ToolResult{Type: "media", Content: textContent, Data: audio.data, MediaType: audio.mimeType, IsError: result.IsError}
	default:
		return ToolResult{Type: "text", Content: textContent, IsError: result.IsError}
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

// describeResource reports the identity and size of a resource whose payload
// cannot be turned into tool output, so the text at least says what is there.
func describeResource(uri, mimeType string, size int) string {
	if uri == "" {
		uri = "untitled"
	}
	if mimeType == "" {
		return fmt.Sprintf("[resource: %s, %d bytes]", uri, size)
	}
	return fmt.Sprintf("[resource: %s (%s, %d bytes)]", uri, mimeType, size)
}

// RefreshTools gets the updated list of tools from the MCP and updates the
// Manager's registry.
func (mgr *Manager) RefreshTools(ctx context.Context, name string) error {
	return mgr.refresh(name, "tools", func(c *Counts) *int { return &c.Tools }, func(session *ClientSession) (int, error) {
		tools, err := getTools(ctx, session)
		if err != nil {
			return 0, err
		}
		return mgr.updateTools(name, tools), nil
	})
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
