package tools

import (
	"context"
	"encoding/json"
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

		// The ToolInfo pipeline only carries the properties map, so any
		// $defs/definitions in the original MCP schema are lost, leaving
		// dangling $ref pointers. Some providers (e.g. Moonshot) validate
		// tool schemas and reject such requests outright. Inline every
		// "#/$defs/..." and "#/definitions/..." reference so the forwarded
		// schema is self-contained.
		defs := map[string]any{}
		for _, key := range []string{"$defs", "definitions"} {
			if d, ok := input[key].(map[string]any); ok {
				for name, def := range d {
					defs[name] = def
				}
			}
		}
		if len(defs) > 0 {
			parameters = resolveRefs(parameters, defs, 0)
		}
	}

	return fantasy.ToolInfo{
		Name:        m.Name(),
		Description: m.tool.Description,
		Parameters:  parameters,
		Required:    required,
	}
}

const maxRefDepth = 64

// resolveRefs returns a copy of node with local JSON Schema references
// ("#/$defs/Name" and "#/definitions/Name") replaced by deep copies of their
// targets. The input MCP schema is cached and shared, so nothing is mutated
// in place. Depth is capped to guard against cyclic definitions.
func resolveRefs(node map[string]any, defs map[string]any, depth int) map[string]any {
	if depth > maxRefDepth {
		return node
	}
	result := make(map[string]any, len(node))
	for key, value := range node {
		switch child := value.(type) {
		case map[string]any:
			if resolved, ok := resolveRef(child, defs, depth); ok {
				result[key] = resolved
				continue
			}
			result[key] = resolveRefs(child, defs, depth+1)
		case []any:
			items := make([]any, len(child))
			for i, item := range child {
				switch elem := item.(type) {
				case map[string]any:
					if resolved, ok := resolveRef(elem, defs, depth); ok {
						items[i] = resolved
						continue
					}
					items[i] = resolveRefs(elem, defs, depth+1)
				default:
					items[i] = elem
				}
			}
			result[key] = items
		default:
			result[key] = value
		}
	}
	return result
}

// resolveRef checks whether node is a local reference and, if so, returns a
// resolved deep copy of its target.
func resolveRef(node map[string]any, defs map[string]any, depth int) (map[string]any, bool) {
	ref, ok := node["$ref"].(string)
	if !ok || len(node) != 1 {
		return nil, false
	}
	var name string
	for _, prefix := range []string{"#/$defs/", "#/definitions/"} {
		if strings.HasPrefix(ref, prefix) {
			name = strings.TrimPrefix(ref, prefix)
			break
		}
	}
	if name == "" {
		return nil, false
	}
	target, ok := defs[name].(map[string]any)
	if !ok {
		return nil, false
	}
	return resolveRefs(deepCopyMap(target), defs, depth+1), true
}

func deepCopyMap(source map[string]any) map[string]any {
	data, err := json.Marshal(source)
	if err != nil {
		return map[string]any{}
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return map[string]any{}
	}
	return result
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
