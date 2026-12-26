package agent

import (
	"context"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/permission"
)

// toolMCP returns the MCP server a tool belongs to, stored in its Meta slot
// when it came from one, or "" for built-in tools.
func toolMCP(t fantasyagent.Tool) string {
	s, _ := t.Meta.(string)
	return s
}

// textResult is a tool result holding text only.
func textResult(s string) fantasyagent.Result { return fantasyagent.Text(s) }

// textErrorResult is an error tool result the model sees as text. The error
// marks the result as an error without halting the run.
func textErrorResult(s string) (fantasyagent.Result, error) {
	return tools.ErrorResult(s)
}

// withResponseMetadata attaches app-only metadata to a result.
func withResponseMetadata(res fantasyagent.Result, meta any) fantasyagent.Result {
	return tools.WithMetadata(res, meta)
}

// newParallelTool builds a parallel fantasy tool from a typed function.
func newParallelTool[T any](name, desc string, fn func(ctx context.Context, params T, call fantasy.ToolCall) (fantasyagent.Result, error)) fantasyagent.Tool {
	return tools.NewParallelTool(name, desc, fn)
}

// reportToolStarts wraps each tool so onStart hears when its calls begin
// running: when the tool runs, and again when a permission prompt it waited
// on is granted, so its duration covers neither queueing nor the wait for
// approval.
func reportToolStarts(agentTools []fantasyagent.Tool, onStart func(callID string)) []fantasyagent.Tool {
	out := make([]fantasyagent.Tool, len(agentTools))
	for i, tool := range agentTools {
		out[i] = tool.With(func(next fantasyagent.RunFunc) fantasyagent.RunFunc {
			return func(ctx context.Context, call fantasy.ToolCall) (fantasyagent.Result, error) {
				onStart(call.ID)
				ctx = permission.WithPromptGranted(ctx, func() { onStart(call.ID) })
				return next(ctx, call)
			}
		})
	}
	return out
}
