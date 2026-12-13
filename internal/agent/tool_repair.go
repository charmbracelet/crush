package agent

import (
	"context"
	"strings"

	"charm.land/fantasy"
	"charm.land/fantasy/jsonrepair"
)

// toolNameAliases maps names models borrow from other agents, mostly
// Claude Code's, to the Crush tool that does the same job. Only the name is
// mapped; arguments in another agent's shape lose fields Crush doesn't know.
var toolNameAliases = map[string]string{
	"read":       "view",
	"read_file":  "view",
	"search":     "grep",
	"todo":       "todos",
	"todo_write": "todos",
	"todowrite":  "todos",
	"ask_user":   "question",
	"job_list":   "job_output",
	"crush_logs": "crush_info",
	"edits":      "edit",
	"multiedit":  "edit",
	"multi_edit": "edit",
	"download":   "fetch",
}

// repairToolCall fixes the tool name of a call that names no tool, then
// repairs malformed JSON input as fantasy does by default. fantasy
// validates the result again, so a call that is still wrong fails as it
// would have.
func repairToolCall(_ context.Context, opts fantasy.ToolCallRepairOptions) (*fantasy.ToolCallContent, error) {
	call := opts.OriginalToolCall
	if name, ok := resolveToolName(call.ToolName, opts.AvailableTools); ok {
		call.ToolName = name
	}
	if repaired, err := jsonrepair.RepairJSON(call.Input); err == nil {
		call.Input = repaired
	}
	return &call, nil
}

// resolveToolName returns the available tool a wrong name meant: the name
// with chat-template markup cut off, ignoring case, else through
// toolNameAliases.
func resolveToolName(name string, tools []fantasy.AgentTool) (string, bool) {
	// Harmony-format models can leak markup into the name, as in
	// "view<|channel|>commentary".
	if i := strings.Index(name, "<|"); i > 0 {
		name = name[:i]
	}
	byLower := make(map[string]string, len(tools))
	for _, t := range tools {
		n := t.Info().Name
		byLower[strings.ToLower(n)] = n
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	if n, ok := byLower[lower]; ok {
		return n, true
	}
	n, ok := byLower[toolNameAliases[lower]]
	return n, ok
}
