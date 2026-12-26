package acp

import (
	"cmp"
	"path/filepath"
	"strings"

	acp "github.com/coder/acp-go-sdk"
	"github.com/tidwall/gjson"

	crushagent "github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/filepathext"
)

// toolKinds tells an ACP client what each built-in Crush tool does, so it
// can pick an icon for the call. Tools missing from it, such as MCP and
// custom tools, are reported as other.
var toolKinds = map[string]acp.ToolKind{
	tools.ViewToolName:             acp.ToolKindRead,
	tools.LSToolName:               acp.ToolKindRead,
	tools.JobOutputToolName:        acp.ToolKindRead,
	tools.JobListToolName:          acp.ToolKindRead,
	tools.CrushInfoToolName:        acp.ToolKindRead,
	tools.DiagnosticsToolName:      acp.ToolKindRead,
	tools.ReferencesToolName:       acp.ToolKindRead,
	tools.SymbolsToolName:          acp.ToolKindRead,
	tools.DefinitionToolName:       acp.ToolKindRead,
	tools.CallHierarchyToolName:    acp.ToolKindRead,
	tools.ListMCPResourcesToolName: acp.ToolKindRead,
	tools.ReadMCPResourceToolName:  acp.ToolKindRead,
	tools.RecallToolName:           acp.ToolKindRead,
	tools.HonchoChatToolName:       acp.ToolKindRead,
	tools.HonchoStatusToolName:     acp.ToolKindRead,
	crushagent.AgentStatusToolName: acp.ToolKindRead,

	tools.EditToolName:          acp.ToolKindEdit,
	tools.MultiEditToolName:     acp.ToolKindEdit,
	tools.WriteToolName:         acp.ToolKindEdit,
	tools.RenameToolName:        acp.ToolKindEdit,
	tools.ReplaceSymbolToolName: acp.ToolKindEdit,

	tools.GlobToolName:         acp.ToolKindSearch,
	tools.GrepToolName:         acp.ToolKindSearch,
	tools.SourcegraphToolName:  acp.ToolKindSearch,
	tools.WebSearchToolName:    acp.ToolKindSearch,
	tools.HonchoSearchToolName: acp.ToolKindSearch,

	tools.BashToolName:       acp.ToolKindExecute,
	tools.TerminalToolName:   acp.ToolKindExecute,
	tools.JobKillToolName:    acp.ToolKindExecute,
	tools.LSPRestartToolName: acp.ToolKindExecute,

	tools.FetchToolName:        acp.ToolKindFetch,
	tools.AgenticFetchToolName: acp.ToolKindFetch,
	tools.WebFetchToolName:     acp.ToolKindFetch,
	tools.DownloadToolName:     acp.ToolKindFetch,

	crushagent.AgentToolName:         acp.ToolKindThink,
	crushagent.AgentDispatchToolName: acp.ToolKindThink,
	crushagent.AgentSendToolName:     acp.ToolKindThink,
	tools.TodosToolName:              acp.ToolKindThink,

	tools.QuestionToolName:       acp.ToolKindOther,
	tools.HonchoRememberToolName: acp.ToolKindOther,
	crushagent.AgentStopToolName: acp.ToolKindOther,
}

// toolInfo describes a Crush tool call for an ACP client: its kind, a short
// human-readable title, and the files it touches. input is the call's raw
// JSON input, which may be empty or invalid; cwd resolves relative paths.
func toolInfo(cwd, name, input string) (kind acp.ToolKind, title string, locations []acp.ToolCallLocation) {
	kind, ok := toolKinds[name]
	if !ok {
		return acp.ToolKindOther, name, nil
	}
	get := func(key string) string {
		return strings.TrimSpace(gjson.Get(input, key).String())
	}

	// Every built-in tool that works on a file or directory names it in
	// file_path or path. Titles show it relative to cwd when it is inside.
	var path, in string
	if p := cmp.Or(get("file_path"), get("path")); p != "" {
		abs := filepath.Clean(filepathext.SmartJoin(cwd, p))
		locations = []acp.ToolCallLocation{{Path: abs}}
		path = displayPath(cwd, abs)
		in = " in " + path
	}

	switch name {
	case tools.ViewToolName:
		title = "Read " + cmp.Or(path, "file")
		if offset := gjson.Get(input, "offset").Int(); offset > 0 && locations != nil {
			locations[0].Line = new(offset + 1)
		}
	case tools.EditToolName, tools.MultiEditToolName:
		title = "Edit " + cmp.Or(path, "file")
	case tools.WriteToolName:
		title = "Write " + cmp.Or(path, "file")
	case tools.LSToolName:
		title = "List " + cmp.Or(path, ".")
	case tools.GlobToolName:
		title = "Find " + cmp.Or(get("pattern"), "files") + in
	case tools.GrepToolName:
		title = "Search for " + cmp.Or(get("pattern"), "text") + in
	case tools.BashToolName:
		title = cmp.Or(titleLine(get("command")), titleLine(get("description")), "Run command")
	case tools.TerminalToolName:
		title = cmp.Or(titleLine(get("command")), titleJoin("Terminal", ": ", get("action")))
	case tools.FetchToolName, tools.WebFetchToolName:
		title = "Fetch " + cmp.Or(get("url"), "URL")
	case tools.DownloadToolName:
		title = "Download " + cmp.Or(get("url"), "file")
	case tools.AgenticFetchToolName:
		if url := get("url"); url != "" {
			title = "Fetch " + url
		} else {
			title = cmp.Or(titleLine(get("prompt")), "Search the web")
		}
	case tools.WebSearchToolName:
		title = titleJoin("Search the web", " for ", get("query"))
	case tools.SourcegraphToolName:
		title = titleJoin("Search Sourcegraph", " for ", get("query"))
	case crushagent.AgentToolName:
		title = cmp.Or(titleLine(get("prompt")), "Run subagent")
	case crushagent.AgentDispatchToolName:
		if label := get("label"); label != "" {
			title = "Start subagent " + label
		} else {
			title = cmp.Or(titleLine(get("prompt")), "Start subagent")
		}
	case crushagent.AgentSendToolName:
		title = titleJoin("Message subagent", " ", get("label"))
	case crushagent.AgentStatusToolName:
		title = "Check subagents"
		if label := get("label"); label != "" {
			title = "Check subagent " + label
		}
	case crushagent.AgentStopToolName:
		title = titleJoin("Stop subagent", " ", get("label"))
	case tools.TodosToolName:
		title = "Update plan"
	case tools.QuestionToolName:
		title = "Ask a question"
	case tools.DiagnosticsToolName:
		title = "Project diagnostics"
		if path != "" {
			title = "Diagnostics for " + path
		}
	case tools.ReferencesToolName:
		title = titleJoin("Find references", " to ", get("symbol")) + in
	case tools.DefinitionToolName:
		title = titleJoin("Find definition", " of ", get("symbol")) + in
	case tools.CallHierarchyToolName:
		direction := " to "
		if get("direction") == "outgoing" {
			direction = " from "
		}
		title = titleJoin("Find calls", direction, get("symbol")) + in
	case tools.SymbolsToolName:
		title = "List symbols" + in
	case tools.RenameToolName:
		title = titleJoin("Rename "+cmp.Or(get("symbol"), "symbol"), " to ", get("new_name")) + in
	case tools.ReplaceSymbolToolName:
		title = "Edit " + cmp.Or(get("symbol"), "symbol") + in
	case tools.LSPRestartToolName:
		title = "Restart language servers"
		if server := get("name"); server != "" {
			title = "Restart " + server + " language server"
		}
	case tools.JobOutputToolName:
		title = titleJoin("Read output of job", " ", get("shell_id"))
	case tools.JobKillToolName:
		title = titleJoin("Kill job", " ", get("shell_id"))
	case tools.JobListToolName:
		title = "List background jobs"
	case tools.CrushInfoToolName:
		title = "Read Crush info"
	case tools.ListMCPResourcesToolName:
		title = titleJoin("List MCP resources", " of ", get("mcp_name"))
	case tools.ReadMCPResourceToolName:
		title = "Read " + cmp.Or(get("uri"), "MCP resource")
	case tools.RecallToolName:
		title = titleJoin("Recall memory", " ", get("id"))
	case tools.HonchoSearchToolName:
		title = titleJoin("Search memory", " for ", get("query"))
	case tools.HonchoChatToolName:
		title = titleJoin("Ask memory", ": ", get("query"))
	case tools.HonchoRememberToolName:
		title = titleJoin("Remember", ": ", get("content"))
	case tools.HonchoStatusToolName:
		title = "Check memory"
	}
	return kind, titleTruncate(cmp.Or(title, name)), locations
}

// displayPath shows the absolute path abs relative to cwd when it is
// inside it.
func displayPath(cwd, abs string) string {
	if rel, err := filepath.Rel(cwd, abs); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return abs
}

// titleJoin returns base followed by sep and value, or base alone when
// value is empty.
func titleJoin(base, sep, value string) string {
	if value == "" {
		return base
	}
	return base + sep + value
}

// titleLine returns the first non-blank line of s, trimmed.
func titleLine(s string) string {
	for line := range strings.Lines(s) {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// titleTruncate shortens s to at most 80 runes, marking the cut with an
// ellipsis, so a long command or prompt still fits a one-line header.
func titleTruncate(s string) string {
	const limit = 80
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit-1]) + "…"
}
