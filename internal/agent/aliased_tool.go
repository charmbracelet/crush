package agent

import (
	"context"
	"encoding/json"
	"log/slog"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
)

// aliasedTool presents an existing tool to the model under an alternative
// name, optionally with alternative parameter names. Info advertises the
// aliased name and schema; Run rewrites the call back to the canonical name
// and parameter names before handing it to the wrapped tool. Hooks,
// permissions, validation and the tool implementation all keep seeing the
// original tool and its original arguments.
//
// Aliases are created per provider by coordinator.buildTools; changing a
// tool's name globally is deliberately not supported.
type aliasedTool struct {
	inner  fantasy.AgentTool
	alias  string
	tool   string
	params map[string]string // model-facing parameter name -> tool parameter name
}

var _ fantasy.AgentTool = (*aliasedTool)(nil)

func newAliasedTool(inner fantasy.AgentTool, alias, tool string, rawParams map[string]string) *aliasedTool {
	return &aliasedTool{
		inner:  inner,
		alias:  alias,
		tool:   tool,
		params: resolveParamAliases(inner, rawParams),
	}
}

func (t *aliasedTool) Info() fantasy.ToolInfo {
	info := t.inner.Info()
	info.Name = t.alias
	info.Parameters = exposedParameters(info.Parameters, t.params)
	info.Required = exposedRequired(info.Required, t.params)
	return info
}

func (t *aliasedTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	call.Name = t.tool
	if len(t.params) > 0 {
		call.Input = remapJSONKeys(call.Input, t.params)
	}
	return t.inner.Run(ctx, call)
}

func (t *aliasedTool) ProviderOptions() fantasy.ProviderOptions {
	return t.inner.ProviderOptions()
}

func (t *aliasedTool) SetProviderOptions(opts fantasy.ProviderOptions) {
	t.inner.SetProviderOptions(opts)
}

// paramSchema returns the tool's parameter properties and whether they live
// under a "properties" key. fantasy's ToolInfo.Parameters is a flat map of
// parameter name to schema; MCP tools may supply a raw JSON Schema object
// with a nested "properties" map.
func paramSchema(parameters map[string]any) (map[string]any, bool) {
	if properties, ok := parameters["properties"].(map[string]any); ok {
		return properties, true
	}
	return parameters, false
}

// resolveParamAliases turns configured name pairs into model param -> tool
// param mappings, checking them against the wrapped tool's actual schema.
// Either argument order is accepted when only one name is a real parameter.
func resolveParamAliases(inner fantasy.AgentTool, raw map[string]string) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	properties, _ := paramSchema(inner.Info().Parameters)
	resolved := make(map[string]string, len(raw))
	for first, second := range raw {
		_, firstExists := properties[first]
		_, secondExists := properties[second]
		var from, to string
		switch {
		case secondExists && !firstExists:
			from, to = first, second
		case firstExists && !secondExists:
			from, to = second, first
		default:
			slog.Warn("Ignoring parameter alias: names do not identify a unique tool parameter", "alias", first, "from", second)
			continue
		}
		if from == to || resolved[from] != "" {
			continue
		}
		resolved[from] = to
	}
	return resolved
}

// exposedParameters rewrites the parameter names in the schema shown to the
// model: tool parameter names become the alias's parameter names.
func exposedParameters(parameters map[string]any, params map[string]string) map[string]any {
	if len(params) == 0 || parameters == nil {
		return parameters
	}
	reverse := make(map[string]string, len(params))
	for from, to := range params {
		reverse[to] = from
	}
	out := make(map[string]any, len(parameters))
	for key, value := range parameters {
		out[key] = value
	}
	properties, nested := paramSchema(out)
	renamed := make(map[string]any, len(properties))
	for name, schema := range properties {
		if alias, ok := reverse[name]; ok {
			renamed[alias] = schema
		} else {
			renamed[name] = schema
		}
	}
	if nested {
		out["properties"] = renamed
	} else {
		out = renamed
	}
	if names, ok := out["required"].([]any); ok {
		renamed := make([]any, len(names))
		for i, value := range names {
			if name, ok := value.(string); ok {
				if alias, ok := reverse[name]; ok {
					renamed[i] = alias
					continue
				}
			}
			renamed[i] = value
		}
		out["required"] = renamed
	}
	return out
}

// exposedRequired renames ToolInfo.Required entries to match the exposed
// schema.
func exposedRequired(required []string, params map[string]string) []string {
	if len(params) == 0 || len(required) == 0 {
		return required
	}
	reverse := make(map[string]string, len(params))
	for from, to := range params {
		reverse[to] = from
	}
	out := make([]string, len(required))
	for i, name := range required {
		if alias, ok := reverse[name]; ok {
			out[i] = alias
		} else {
			out[i] = name
		}
	}
	return out
}

// remapJSONKeys renames top-level keys of a tool call's JSON input. A real
// parameter name wins when the model sends both spellings.
func remapJSONKeys(input string, params map[string]string) string {
	if input == "" {
		return input
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(input), &object); err != nil || object == nil {
		return input
	}
	changed := false
	for from, to := range params {
		value, ok := object[from]
		if !ok {
			continue
		}
		if _, exists := object[to]; !exists {
			object[to] = value
		}
		delete(object, from)
		changed = true
	}
	if !changed {
		return input
	}
	encoded, err := json.Marshal(object)
	if err != nil {
		return input
	}
	return string(encoded)
}

// resolveToolAliases turns the raw name pairs from provider config into
// alias -> tool mappings using the tools actually registered for the agent.
// Either argument order of `--tool-alias` is accepted when exactly one name
// is a registered tool. Ambiguous pairs, unknown tools, aliases that collide
// with a real tool name, and duplicate aliases are ignored.
func resolveToolAliases(toolNames []string, raw map[string]string) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	known := make(map[string]bool, len(toolNames))
	for _, name := range toolNames {
		known[name] = true
	}
	resolved := make(map[string]string, len(raw))
	for first, second := range raw {
		var alias, tool string
		switch {
		case known[second] && !known[first]:
			alias, tool = first, second
		case known[first] && !known[second]:
			alias, tool = second, first
		default:
			continue
		}
		if !config.ValidToolAliasName(alias) || known[alias] || alias == tool || resolved[alias] != "" {
			continue
		}
		resolved[alias] = tool
	}
	return resolved
}

// applyToolAliases adds one extra view of a tool per alias configured for the
// provider. The canonical tool stays available so existing conversations and
// configurations keep working. Wrapper order matters: callers pass tools
// already wrapped with hooks, so hooks keep observing canonical tool names
// while the model only sees (and calls) the alias.
func applyToolAliases(tools []fantasy.AgentTool, raw map[string]string, paramAliases map[string]map[string]string) []fantasy.AgentTool {
	if len(raw) == 0 {
		return tools
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Info().Name)
	}
	aliases := resolveToolAliases(names, raw)
	if len(aliases) == 0 {
		return tools
	}
	byTool := make(map[string][]string, len(aliases))
	for alias, tool := range aliases {
		byTool[tool] = append(byTool[tool], alias)
	}
	out := make([]fantasy.AgentTool, 0, len(tools)+len(aliases))
	out = append(out, tools...)
	for _, tool := range tools {
		name := tool.Info().Name
		for _, alias := range byTool[name] {
			out = append(out, newAliasedTool(tool, alias, name, paramAliases[alias]))
		}
	}
	return out
}
