package tools

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/permission"
)

// GetMCPTools gets the currently available tools of the MCP servers mgr
// manages.
func GetMCPTools(mgr *mcp.Manager, permissions permission.Service, wd string) []*Tool {
	var result []*Tool
	for mcpName, tools := range mgr.Tools() {
		for _, tool := range tools {
			result = append(result, newMCPTool(mcpName, tool, mgr, permissions, wd))
		}
	}
	return result
}

// Tool is a tool from an MCP server. It embeds its v2 agent tool, and
// carries the MCP server and tool names so callers can filter or group MCP
// tools.
type Tool struct {
	fantasyagent.Tool
	mcpName     string
	tool        *mcp.Tool
	mgr         *mcp.Manager
	permissions permission.Service
	workingDir  string
}

func newMCPTool(mcpName string, tool *mcp.Tool, mgr *mcp.Manager, permissions permission.Service, wd string) *Tool {
	m := &Tool{
		mcpName:     mcpName,
		tool:        tool,
		mgr:         mgr,
		permissions: permissions,
		workingDir:  wd,
	}
	parameters, required := m.buildInfo()
	m.Tool = fantasyagent.Tool{
		Name:        mcpname.Tool(mcpName, tool.Name),
		Description: tool.Description,
		Schema:      objectSchema(parameters, required),
		Run:         m.run,
		Meta:        mcpName,
	}
	return m
}

func (m *Tool) Name() string {
	return mcpname.Tool(m.mcpName, m.tool.Name)
}

func (m *Tool) MCP() string {
	return m.mcpName
}

func (m *Tool) MCPToolName() string {
	return m.tool.Name
}

// buildInfo returns the tool's parameters and required names, computed once
// when the tool is made because inlining $refs can be expensive.
func (m *Tool) buildInfo() (map[string]any, []string) {
	parameters := make(map[string]any)
	required := make([]string, 0)

	if schema, ok := m.tool.InputSchema.(map[string]any); ok {
		budget := maxInlineNodes
		input, _ := inlineRefs(schema, schema, nil, &budget).(map[string]any)
		if props, ok := input["properties"].(map[string]any); ok {
			parameters = props
		}
		if req, ok := input["required"].([]any); ok {
			// Convert []any -> []string when elements are strings
			for _, v := range req {
				if s, ok := v.(string); ok {
					required = append(required, s)
				}
			}
		} else if reqStr, ok := input["required"].([]string); ok {
			// Handle case where it's already []string
			required = reqStr
		}
	}

	return parameters, required
}

// maxInlineNodes caps how many schema nodes inlineRefs visits, so shared
// definitions referenced from many places cannot expand exponentially.
const maxInlineNodes = 10000

// inlineRefs returns a copy of node with every local $ref (a JSON pointer
// starting with "#") replaced by the value it points to, resolved against
// root. Providers only receive the properties, so the root $defs would
// otherwise be dropped and leave the references dangling. Recursive,
// unresolvable, and non-local references, and references met after budget
// nodes have been visited, become {} (accept anything).
func inlineRefs(node, root any, expanding []string, budget *int) any {
	*budget--
	switch n := node.(type) {
	case []any:
		out := make([]any, len(n))
		for i, v := range n {
			out[i] = inlineRefs(v, root, expanding, budget)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(n))
		ref, isRef := n["$ref"].(string)
		for k, v := range n {
			if k == "$ref" || (isRef && (k == "$defs" || k == "definitions")) {
				continue
			}
			out[k] = inlineRefs(v, root, expanding, budget)
		}
		if !isRef {
			return out
		}
		var target any = map[string]any{}
		if resolved, ok := resolveLocalRef(root, ref); ok && *budget > 0 && !slices.Contains(expanding, ref) {
			target = inlineRefs(resolved, root, append(expanding, ref), budget)
		}
		resolved, _ := target.(map[string]any)
		merged := make(map[string]any, len(resolved)+len(out))
		maps.Copy(merged, resolved)
		maps.Copy(merged, out)
		return merged
	default:
		return node
	}
}

// resolveLocalRef follows a JSON pointer fragment such as "#/$defs/X" from
// root.
func resolveLocalRef(root any, ref string) (any, bool) {
	fragment, ok := strings.CutPrefix(ref, "#")
	if !ok {
		return nil, false
	}
	fragment, err := url.PathUnescape(fragment)
	if err != nil {
		return nil, false
	}
	if fragment == "" {
		return root, true
	}
	tokens, ok := strings.CutPrefix(fragment, "/")
	if !ok {
		return nil, false
	}
	node := root
	for token := range strings.SplitSeq(tokens, "/") {
		token = strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
		switch n := node.(type) {
		case map[string]any:
			child, ok := n[token]
			if !ok {
				return nil, false
			}
			node = child
		case []any:
			i, err := strconv.Atoi(token)
			if err != nil || i < 0 || i >= len(n) {
				return nil, false
			}
			node = n[i]
		default:
			return nil, false
		}
	}
	return node, true
}

func (m *Tool) run(ctx context.Context, call fantasy.ToolCall) (fantasyagent.Result, error) {
	sessionID := GetSessionFromContext(ctx)
	if sessionID == "" {
		return fantasyagent.Result{}, fmt.Errorf("session ID is required for creating a new file")
	}
	// A channel-scoped tool is callable from a local turn (channel ==
	// "", so the TUI user can ask the agent to send via Signal) and from
	// turns originating on its own channel, but not from other channels.
	ch := GetChannelFromContext(ctx)
	if state, ok := m.mgr.GetState(m.mcpName); ok && state.Channel && ch != "" && ch != m.mcpName {
		return ErrorResult("This channel tool is only available for messages from its originating channel.")
	}

	p, err := m.permissions.Request(
		ctx,
		permission.CreatePermissionRequest{
			SessionID:   sessionID,
			ToolCallID:  call.ID,
			Path:        m.workingDir,
			ToolName:    m.Name(),
			Action:      "execute",
			Description: fmt.Sprintf("execute %s with the following parameters:", m.Name()),
			Params:      string(call.Input),
		},
	)
	if err != nil {
		return fantasyagent.Result{}, err
	}
	if !p {
		return NewPermissionDeniedResponse()
	}

	result, err := m.mgr.RunTool(ctx, m.mcpName, m.tool.Name, string(call.Input))
	if err != nil {
		return ErrorResult(err.Error())
	}

	if result.IsError {
		return ErrorResult(result.Content)
	}

	return mcpToolResponse(ctx, result)
}

// mcpToolResponse hands a successful result to the model. One that cannot
// see images still gets the text that came with them.
func mcpToolResponse(ctx context.Context, result mcp.ToolResult) (fantasyagent.Result, error) {
	if result.Type == "text" {
		return TextResult(result.Content), nil
	}
	if !GetSupportsImagesFromContext(ctx) {
		unsupported, err := UnsupportedMediaResponse(GetModelNameFromContext(ctx))
		if result.Content == "" {
			return unsupported, err
		}
		return TextResult(result.Content + "\n\n" + resultText(unsupported)), nil
	}
	response := MediaResult(result.MediaType, result.Data)
	if result.Content != "" {
		response.Parts = append([]fantasy.Part{fantasy.TextPart(result.Content)}, response.Parts...)
	}
	return response, nil
}
