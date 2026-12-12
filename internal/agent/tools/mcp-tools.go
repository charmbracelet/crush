package tools

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/permission"
)

// whitelistDockerTools contains Docker MCP tools that don't require permission.
var whitelistDockerTools = []string{
	mcpname.Tool(config.DockerMCPName, "mcp-find"),
	mcpname.Tool(config.DockerMCPName, "mcp-add"),
	mcpname.Tool(config.DockerMCPName, "mcp-remove"),
	mcpname.Tool(config.DockerMCPName, "mcp-config-set"),
	mcpname.Tool(config.DockerMCPName, "code-mode"),
}

// GetMCPTools gets all the currently available MCP tools.
func GetMCPTools(permissions permission.Service, cfg *config.ConfigStore, wd string) []*Tool {
	var result []*Tool
	for mcpName, tools := range mcp.Tools() {
		for _, tool := range tools {
			result = append(result, &Tool{
				mcpName:     mcpName,
				tool:        tool,
				permissions: permissions,
				workingDir:  wd,
				cfg:         cfg,
			})
		}
	}
	return result
}

// Tool is a tool from a MCP.
type Tool struct {
	mcpName         string
	tool            *mcp.Tool
	cfg             *config.ConfigStore
	permissions     permission.Service
	workingDir      string
	providerOptions fantasy.ProviderOptions
}

func (m *Tool) SetProviderOptions(opts fantasy.ProviderOptions) {
	m.providerOptions = opts
}

func (m *Tool) ProviderOptions() fantasy.ProviderOptions {
	return m.providerOptions
}

// dereferenceSchema inlines local $ref targets ($defs and definitions) so the
// schema survives Info()'s properties/required-only round trip. A $ref cycle is
// cut by the depth limit rather than resolved forever.
func dereferenceSchema(schema map[string]any) map[string]any {
	defs, _ := schema["$defs"].(map[string]any)
	if defs == nil {
		defs, _ = schema["definitions"].(map[string]any)
	}
	if defs == nil {
		return schema
	}

	const maxDepth = 32
	var resolve func(any, int) any
	resolve = func(v any, depth int) any {
		if depth > maxDepth {
			return v
		}
		switch node := v.(type) {
		case map[string]any:
			if ref, ok := node["$ref"].(string); ok {
				name := strings.TrimPrefix(strings.TrimPrefix(ref, "#/$defs/"), "#/definitions/")
				if name != ref {
					if target, ok := defs[name].(map[string]any); ok {
						return resolve(target, depth+1)
					}
				}
			}
			out := make(map[string]any, len(node))
			for k, child := range node {
				if k == "$defs" || k == "definitions" {
					continue
				}
				out[k] = resolve(child, depth+1)
			}
			return out
		case []any:
			out := make([]any, len(node))
			for i, child := range node {
				out[i] = resolve(child, depth+1)
			}
			return out
		default:
			return v
		}
	}

	if resolved, ok := resolve(schema, 0).(map[string]any); ok {
		return resolved
	}
	return schema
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

func (m *Tool) Info() fantasy.ToolInfo {
	parameters := make(map[string]any)
	required := make([]string, 0)

	if input, ok := m.tool.InputSchema.(map[string]any); ok {
		input = dereferenceSchema(input)
		if props, ok := input["properties"].(map[string]any); ok {
			parameters = describeParameters(props)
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

	return fantasy.ToolInfo{
		Name:        m.Name(),
		Description: m.tool.Description,
		Parameters:  parameters,
		Required:    required,
	}
}

func (m *Tool) Run(ctx context.Context, params fantasy.ToolCall) (fantasy.ToolResponse, error) {
	sessionID := GetSessionFromContext(ctx)
	if sessionID == "" {
		return fantasy.ToolResponse{}, fmt.Errorf("session ID is required for creating a new file")
	}
	// A channel-scoped tool is callable from a local turn (channel ==
	// "", so the TUI user can ask the agent to send via Signal) and from
	// turns originating on its own channel, but not from other channels.
	ch := GetChannelFromContext(ctx)
	if state, ok := mcp.GetState(m.mcpName); ok && state.Channel && ch != "" && ch != m.mcpName {
		return fantasy.NewTextErrorResponse("This channel tool is only available for messages from its originating channel."), nil
	}

	// Skip permission for whitelisted Docker MCP tools.
	if !slices.Contains(whitelistDockerTools, params.Name) {
		permissionDescription := fmt.Sprintf("execute %s with the following parameters:", m.Info().Name)
		p, err := m.permissions.Request(
			ctx,
			permission.CreatePermissionRequest{
				SessionID:   sessionID,
				ToolCallID:  params.ID,
				Path:        m.workingDir,
				ToolName:    m.Info().Name,
				Action:      "execute",
				Description: permissionDescription,
				Params:      params.Input,
			},
		)
		if err != nil {
			return fantasy.ToolResponse{}, err
		}
		if !p {
			return NewPermissionDeniedResponse(), nil
		}
	}

	result, err := mcp.RunTool(ctx, m.cfg, m.mcpName, m.tool.Name, params.Input)
	if err != nil {
		return fantasy.NewTextErrorResponse(err.Error()), nil
	}

	switch result.Type {
	case "image", "media":
		if !GetSupportsImagesFromContext(ctx) {
			return UnsupportedMediaResponse(GetModelNameFromContext(ctx)), nil
		}

		var response fantasy.ToolResponse
		if result.Type == "image" {
			response = fantasy.NewImageResponse(result.Data, result.MediaType)
		} else {
			response = fantasy.NewMediaResponse(result.Data, result.MediaType)
		}
		response.Content = result.Content
		return response, nil
	default:
		return fantasy.NewTextResponse(result.Content), nil
	}
}
