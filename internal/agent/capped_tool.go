package agent

import (
	"context"
	"fmt"
	"log/slog"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/shell"
)

// maxToolResultBytes bounds the text any single tool result may place in
// the conversation. Tools with their own limits (bash, view, fetch, MCP)
// stay well below it; this catches the rest, where one oversized result
// would otherwise ride along in every later request and push it past the
// model's context window for good.
const maxToolResultBytes = 256 << 10

// cappedTool hides secrets in the result of the wrapped tool, then bounds
// its content.
type cappedTool struct {
	fantasy.AgentTool
	spillDir string
}

// capToolResults wraps each tool so its result is free of secrets and
// bounded before it reaches the model. Wrapping happens after channel and
// MCP filtering, which identify MCP tools by their concrete type.
func capToolResults(agentTools []fantasy.AgentTool, spillDir string) []fantasy.AgentTool {
	if len(agentTools) == 0 {
		return agentTools
	}
	capped := make([]fantasy.AgentTool, len(agentTools))
	for i, tool := range agentTools {
		capped[i] = &cappedTool{AgentTool: tool, spillDir: spillDir}
	}
	return capped
}

func (t *cappedTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	resp, err := t.AgentTool.Run(ctx, call)
	// Secrets go before capping so a cut never leaves part of one behind.
	// Only what the cap keeps needs them hidden, and hiding them in all of
	// a large result is slow; reading the spilled file back hides the rest.
	resp.Content = redact.Note(ctx, capToolResult(redact.Window(ctx, resp.Content, maxToolResultBytes), t.spillDir))
	// Metadata never reaches the model, but it is what the UI shows and
	// the session keeps.
	resp.Metadata = redact.JSON(ctx, resp.Metadata)
	// The model also sees the text of a returned error.
	if err != nil {
		if msg := redact.Secrets(ctx, err.Error()); msg != err.Error() {
			err = redactedError{msg: msg, err: err}
		}
	}
	return resp, err
}

// capToolResult keeps the head of oversized content and spills the full
// text to a file the agent can read back.
func capToolResult(content, spillDir string) string {
	if len(content) <= maxToolResultBytes {
		return content
	}
	kept := tools.TruncateUTF8(content, maxToolResultBytes)
	note := fmt.Sprintf("[Output truncated to its first %d of %d bytes.]", len(kept), len(content))
	if path, err := shell.SpillOutput(content, spillDir); err == nil {
		note = fmt.Sprintf("[Output truncated to its first %d of %d bytes. Full output: %s]", len(kept), len(content), path)
	} else {
		slog.Debug("Could not spill tool result", "dir", spillDir, "error", err)
	}
	return kept + "\n\n" + note
}

// redactedError shows a tool error's message with its secrets hidden while
// keeping the original in its chain, so errors.Is and errors.As still reach
// it.
type redactedError struct {
	msg string
	err error
}

func (e redactedError) Error() string { return e.msg }
func (e redactedError) Unwrap() error { return e.err }
