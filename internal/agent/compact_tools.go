package agent

import "github.com/charmbracelet/crush/internal/agent/tools"

// compactToolsMaxContext is the largest context window whose model is built
// without the tools in compactOmittedTools.
const compactToolsMaxContext = 64 * 1024

// compactOmittedTools are optional tools a small model is built without,
// since each one's description is paid on every request and small models
// rarely use them well. Subagents stay: interactive sessions reach them only
// through agent_dispatch.
var compactOmittedTools = []string{
	tools.SourcegraphToolName,
	tools.TerminalToolName,
	tools.CallHierarchyToolName,
	tools.DefinitionToolName,
	tools.ReferencesToolName,
	tools.RenameToolName,
	tools.ReplaceSymbolToolName,
	tools.LSPRestartToolName,
	tools.SymbolsToolName,
}

// omittedTools returns the tools a model is built without: the optional
// ones, for a model with a small context window while the prompt is compact.
// The tool list and the system prompt both use it, so they agree.
func (c *coordinator) omittedTools(m Model) []string {
	window := int64(m.CatwalkCfg.ContextWindow)
	if !c.cfg.Config().Options.UseCompactPrompt() || window <= 0 || window > compactToolsMaxContext {
		return nil
	}
	return compactOmittedTools
}

// viewReadLimit halves view's default read at 16K tokens or less, where evals
// showed it halves view output and compactions.
func viewReadLimit(m Model) int {
	if w := m.CatwalkCfg.ContextWindow; w > 0 && w <= 16*1024 {
		return tools.DefaultReadLimit / 2
	}
	return tools.DefaultReadLimit
}
