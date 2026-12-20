package agent

import (
	"context"
	"encoding/json"
	"strings"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/jsonrepair"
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
func repairToolCall(_ context.Context, call fantasy.ToolCall, _ error, available []fantasyagent.Tool) (fantasy.ToolCall, bool) {
	changed := false
	if name, ok := resolveToolName(call.Name, available); ok && name != call.Name {
		call.Name = name
		changed = true
	}
	input := string(call.Input)
	if call.Invalid {
		var raw string
		if json.Unmarshal(call.Input, &raw) == nil {
			input = raw
		}
	}
	if repaired, ok := jsonrepair.Repair([]byte(input)); ok && string(repaired) != input {
		if json.Valid(repaired) {
			call.Input = repaired
			call.Invalid = false
			changed = true
		}
	}
	return call, changed
}

// resolveToolName returns the available tool a wrong name meant: the name
// with chat-template markup cut off, ignoring case, else through
// toolNameAliases.
func resolveToolName(name string, tools []fantasyagent.Tool) (string, bool) {
	// Harmony-format models can leak markup into the name, as in
	// "view<|channel|>commentary".
	if i := strings.Index(name, "<|"); i > 0 {
		name = name[:i]
	}
	byLower := make(map[string]string, len(tools))
	for _, t := range tools {
		byLower[strings.ToLower(t.Name)] = t.Name
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	if n, ok := byLower[lower]; ok {
		return n, true
	}
	n, ok := byLower[toolNameAliases[lower]]
	return n, ok
}
