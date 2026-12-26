package agent

import (
	"context"
	"fmt"
	"log/slog"
	"unicode/utf8"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/shell"
)

// maxToolResultBytes bounds the text any single tool result may place in the
// conversation. Tools with their own limits (bash, view, fetch, MCP) stay well
// below it; this catches the rest, where one oversized result would otherwise
// ride along in every later request and push it past the model's context
// window for good.
const maxToolResultBytes = 256 << 10

// minToolResultBytes keeps a capped result useful in even a tiny window.
const minToolResultBytes = 6000

// toolResultLimit sizes the cap to a model's context window: about a tenth
// of it at four bytes a token, within minToolResultBytes and
// maxToolResultBytes. One large result would otherwise fill most of a small
// model's window.
func toolResultLimit(contextWindow int64) int {
	if contextWindow <= 0 {
		return maxToolResultBytes
	}
	return int(min(max(contextWindow*4/10, minToolResultBytes), maxToolResultBytes))
}

// capToolResults wraps each tool so its result is free of secrets and bounded
// before it reaches the model. Wrapping happens after channel and MCP
// filtering, which identify MCP tools by their fantasyagent.Tool metadata.
func capToolResults(agentTools []fantasyagent.Tool, spillDir string, limit int) []fantasyagent.Tool {
	if len(agentTools) == 0 {
		return agentTools
	}
	capped := make([]fantasyagent.Tool, len(agentTools))
	for i, tool := range agentTools {
		capped[i] = tool.With(func(next fantasyagent.RunFunc) fantasyagent.RunFunc {
			return func(ctx context.Context, call fantasy.ToolCall) (fantasyagent.Result, error) {
				res, err := next(ctx, call)
				// Secrets go before capping so a cut never leaves part of one behind.
				// Only what the cap keeps needs them hidden, and hiding them in
				// all of a large result is slow; reading the spilled file back hides
				// the rest.
				for j := range res.Parts {
					if res.Parts[j].Kind != fantasy.PartText {
						continue
					}
					text := redact.Window(ctx, res.Parts[j].Text, limit)
					text = capToolResult(text, spillDir, limit)
					res.Parts[j].Text = redact.Note(ctx, text)
				}
				// Metadata never reaches the model, but it is what the UI shows and
				// the session keeps.
				if meta, ok := res.Meta.(string); ok {
					res.Meta = redact.JSON(ctx, meta)
				}
				// The model also sees the text of a returned error.
				if err != nil {
					if msg := redact.Secrets(ctx, err.Error()); msg != err.Error() {
						err = redactedError{msg: msg, err: err}
					}
				}
				return res, err
			}
		})
	}
	return capped
}

// capToolResult keeps the head and tail of oversized content, where a
// command's start and its result or error sit, and spills the full text to a
// file the agent can read back.
func capToolResult(content, spillDir string, limit int) string {
	if len(content) <= limit {
		return content
	}
	head := tools.TruncateUTF8(content, limit/2)
	tail := tailUTF8(content, limit/2)
	note := fmt.Sprintf("[%d of %d bytes cut from the middle.]", len(content)-len(head)-len(tail), len(content))
	if path, err := shell.SpillOutput(content, spillDir); err == nil {
		note = fmt.Sprintf("[%d of %d bytes cut from the middle. Full output: %s; read the part you need with view offset/limit, or grep it.]", len(content)-len(head)-len(tail), len(content), path)
	} else {
		slog.Debug("Could not spill tool result", "dir", spillDir, "error", err)
	}
	return head + "\n\n" + note + "\n\n" + tail
}

// tailUTF8 returns at most n bytes from the end of s, starting on a rune.
func tailUTF8(s string, n int) string {
	start := max(len(s)-n, 0)
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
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
