package agent

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"

	fantasyagent "charm.land/fantasy/v2/agent"
)

// maxTextToolCallReply bounds the replies checked for a tool call written as
// text. A real answer is usually longer; a stray invocation is one line.
const maxTextToolCallReply = 400

// maxTextToolCallArgs is how many bare words may follow a tool name before
// the line reads as prose rather than an invocation.
const maxTextToolCallArgs = 3

// leakedToolCallJSON matches the tail of a tool call's JSON arguments that
// leaked into the reply text, as in `": {"entry": "..."}}`.
var leakedToolCallJSON = regexp.MustCompile(`^\s*"?\s*:\s*\{.*\}\s*\}?\s*$`)

// textToolCall reports whether a reply that ran no tools is only a tool
// call written as text: every line starts with an available tool's name
// (`view /path`, `view("/path")`), or the reply is a fragment of leaked
// tool-call JSON. Nothing ran, so the turn would end having done nothing.
func textToolCall(reply string, toolNames []string) bool {
	reply = strings.TrimSpace(reply)
	if jsonToolCall(reply, toolNames) {
		return true
	}
	if reply == "" || len(reply) > maxTextToolCallReply {
		return false
	}
	if leakedToolCallJSON.MatchString(reply) {
		return true
	}
	for line := range strings.SplitSeq(reply, "\n") {
		line = strings.Trim(strings.TrimSpace(line), "`")
		if line == "" {
			continue
		}
		name, rest, _ := strings.Cut(line, " ")
		if i := strings.IndexByte(name, '('); i > 0 {
			name, rest = name[:i], name[i:]
		}
		rest = strings.TrimSpace(rest)
		if !slices.Contains(toolNames, name) || rest == "" {
			return false
		}
		// Arguments, not prose: parenthesized arguments, or at most a few
		// bare words like a path and a flag. JSON arguments are checked
		// whole by jsonToolCall.
		if !strings.HasPrefix(rest, "(") && len(strings.Fields(rest)) > maxTextToolCallArgs {
			return false
		}
	}
	return true
}

func toolNames(agentTools []fantasyagent.Tool) []string {
	names := make([]string, 0, len(agentTools))
	for _, t := range agentTools {
		names = append(names, t.Name)
	}
	return names
}

// jsonToolCall reports whether reply is a tool's name followed by its
// arguments as one JSON object, at any length: `question {"questions": ...}`.
func jsonToolCall(reply string, toolNames []string) bool {
	i := strings.IndexFunc(reply, unicode.IsSpace)
	if i < 0 {
		return false
	}
	name, rest := reply[:i], strings.TrimSpace(reply[i:])
	return slices.Contains(toolNames, name) && strings.HasPrefix(rest, "{") && json.Valid([]byte(rest))
}
