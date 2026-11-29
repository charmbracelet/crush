package tools

import (
	"context"
	"log/slog"
	"maps"

	"charm.land/fantasy"
)

// AliasResolver normalizes tool names emitted by providers into the canonical
// names Crush dispatches on.
type AliasResolver struct {
	aliases map[string]string
}

// NewAliasResolver builds a resolver from global and provider-scoped aliases.
// Provider entries take precedence. Aliases that shadow an available tool, or
// that point at a tool which is not available, are dropped.
func NewAliasResolver(global, provider map[string]string, available []fantasy.AgentTool) *AliasResolver {
	aliases := make(map[string]string, len(global)+len(provider))
	maps.Copy(aliases, global)
	maps.Copy(aliases, provider)

	known := make(map[string]struct{}, len(available))
	for _, tool := range available {
		known[tool.Info().Name] = struct{}{}
	}

	for alias, canonical := range aliases {
		if alias == "" || canonical == "" || alias == canonical {
			delete(aliases, alias)
			continue
		}
		if _, ok := known[alias]; ok {
			slog.Warn("Ignoring tool alias that shadows an available tool", "alias", alias)
			delete(aliases, alias)
			continue
		}
		if _, ok := known[canonical]; !ok {
			slog.Warn("Ignoring tool alias with unknown target", "alias", alias, "tool", canonical)
			delete(aliases, alias)
		}
	}

	return &AliasResolver{aliases: aliases}
}

// Resolve returns the canonical tool name for a provider-emitted name.
func (r *AliasResolver) Resolve(name string) (string, bool) {
	canonical, ok := r.aliases[name]
	return canonical, ok
}

// RepairToolCall rewrites an unrecognized tool name before fantasy validates
// and dispatches the call. Returning nil leaves fantasy's default repair path
// intact for calls that are not aliases.
func (r *AliasResolver) RepairToolCall(_ context.Context, opts fantasy.ToolCallRepairOptions) (*fantasy.ToolCallContent, error) {
	canonical, ok := r.Resolve(opts.OriginalToolCall.ToolName)
	if !ok {
		return nil, nil
	}
	repaired := opts.OriginalToolCall
	repaired.ToolName = canonical
	return &repaired, nil
}
