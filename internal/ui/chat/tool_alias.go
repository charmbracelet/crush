package chat

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
)

// displayCanonicalTools is the set of real tool names the transcript knows
// about. It resolves the direction of a provider's raw tool-alias pairs when
// rendering messages recorded before aliases were canonicalized at storage
// time.
func displayCanonicalTools() map[string]bool {
	return map[string]bool{
		agent.SubagentToolName:         true,
		agent.AgentDispatchToolName:    true,
		agent.AgentSendToolName:        true,
		agent.AgentStopToolName:        true,
		agent.AgentStatusToolName:      true,
		tools.EditToolName:             true,
		tools.ExecuteToolName:          true,
		tools.GlobToolName:             true,
		tools.GrepToolName:             true,
		tools.ListMCPResourcesToolName: true,
		tools.QuestionToolName:         true,
		tools.ReadToolName:             true,
		tools.ReadMCPResourceToolName:  true,
		tools.ShellToolName:            true,
		tools.SkillToolName:            true,
		tools.WriteToolName:            true,
	}
}

// ToolAliasesForProvider resolves a provider's raw tool-alias pairs into
// alias -> canonical tool names. Direction is inferred from the real tool
// names Crush knows, mirroring how the agent resolves aliases at runtime.
// When providerID is empty, aliases from all providers are merged. The result
// is used only to render historical messages; it never affects dispatch.
func ToolAliasesForProvider(cfg *config.Config, providerID string) map[string]string {
	if cfg == nil || cfg.Providers == nil {
		return nil
	}
	known := displayCanonicalTools()
	resolve := func(raw map[string]string) map[string]string {
		if len(raw) == 0 {
			return nil
		}
		out := make(map[string]string, len(raw))
		for first, second := range raw {
			var alias, canonical string
			switch {
			case known[second] && !known[first]:
				alias, canonical = first, second
			case known[first] && !known[second]:
				alias, canonical = second, first
			default:
				continue
			}
			if alias == "" || alias == canonical || out[alias] != "" {
				continue
			}
			out[alias] = canonical
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}

	if providerID != "" {
		provider, ok := cfg.Providers.Get(providerID)
		if !ok {
			return nil
		}
		return resolve(provider.ToolAliases)
	}

	var merged map[string]string
	for _, provider := range cfg.Providers.Seq2() {
		for alias, canonical := range resolve(provider.ToolAliases) {
			if merged == nil {
				merged = make(map[string]string)
			}
			merged[alias] = canonical
		}
	}
	return merged
}

// WithToolAliasesForProvider renders historical tool calls recorded under a
// provider alias using the canonical tool's view.
func WithToolAliasesForProvider(cfg *config.Config, providerID string) AssistantMessageOption {
	return WithToolAliases(ToolAliasesForProvider(cfg, providerID))
}

// normalizeLegacyReadResult rebuilds the metadata the read renderer needs for
// results recorded before read calls stored structured metadata. Older
// sessions kept only the model-facing "<file>" block, so without this the
// friendly read view falls back to raw numbered text.
func normalizeLegacyReadResult(call message.ToolCall, result message.ToolResult) message.ToolResult {
	if call.Name != tools.ReadToolName || result.Metadata != "" || !strings.HasPrefix(result.Content, "<file>") {
		return result
	}
	content, ok := legacyReadContent(result.Content)
	if !ok {
		return result
	}
	var params tools.ReadParams
	_ = json.Unmarshal([]byte(call.Input), &params)
	meta, err := json.Marshal(tools.ReadResponseMetadata{
		FilePath: params.FilePath,
		Content:  content,
	})
	if err != nil {
		return result
	}
	result.Metadata = string(meta)
	return result
}

// legacyReadContent strips the "<file>" wrapper and line-number prefixes from
// a legacy read result, returning the raw file content.
func legacyReadContent(raw string) (string, bool) {
	const openTag = "<file>"
	const closeTag = "</file>"
	start := strings.Index(raw, openTag)
	if start < 0 {
		return "", false
	}
	start += len(openTag)
	end := strings.Index(raw[start:], closeTag)
	if end < 0 {
		return "", false
	}

	var out []string
	for _, line := range strings.Split(raw[start:start+end], "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "(File has more lines.") {
			continue
		}
		if idx := strings.Index(line, "|"); idx >= 0 {
			if _, err := strconv.Atoi(strings.TrimSpace(line[:idx])); err == nil {
				out = append(out, line[idx+1:])
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), true
}
