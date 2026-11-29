package agent

import (
	"context"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
)

// aliasedTool presents an existing tool to the model under an alternative
// name. Only the name advertised by Info changes: Run rewrites the call back
// to the canonical name before handing it to the wrapped tool, so hooks,
// permissions, argument validation and the tool implementation all keep
// seeing the original tool and its original arguments.
//
// Aliases are created per provider by coordinator.buildTools; changing a
// tool's name globally is deliberately not supported.
type aliasedTool struct {
	inner fantasy.AgentTool
	alias string
	tool  string
}

var _ fantasy.AgentTool = (*aliasedTool)(nil)

func newAliasedTool(inner fantasy.AgentTool, alias, tool string) *aliasedTool {
	return &aliasedTool{inner: inner, alias: alias, tool: tool}
}

func (t *aliasedTool) Info() fantasy.ToolInfo {
	info := t.inner.Info()
	info.Name = t.alias
	return info
}

func (t *aliasedTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	call.Name = t.tool
	return t.inner.Run(ctx, call)
}

func (t *aliasedTool) ProviderOptions() fantasy.ProviderOptions {
	return t.inner.ProviderOptions()
}

func (t *aliasedTool) SetProviderOptions(opts fantasy.ProviderOptions) {
	t.inner.SetProviderOptions(opts)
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
// while the model only ever calls the aliases.
func applyToolAliases(tools []fantasy.AgentTool, raw map[string]string) []fantasy.AgentTool {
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
			out = append(out, newAliasedTool(tool, alias, name))
		}
	}
	return out
}
