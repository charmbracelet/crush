package agent

import (
	"context"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/tracing"
)

// tracingTool gives each call to the tool a span, with what it was asked
// and what it answered. It does nothing while tracing is off.
type tracingTool struct {
	fantasy.AgentTool
}

// Run implements [fantasy.AgentTool].
func (t tracingTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	// Not in a run, or the workspace's tracing is off: nothing to be a step of.
	tracer := tracing.FromRun(ctx)
	if !tracer.Enabled() {
		return t.AgentTool.Run(ctx, call)
	}
	ctx, span := tracer.StartTool(ctx, call.Name, call.Input, call.ID)
	resp, err := t.AgentTool.Run(ctx, call)
	span.End(ctx, resp.Content, err, resp.IsError)
	return resp, err
}

// traceTools wraps each tool so its calls are traced. The wrapper is meant to
// be the outermost one, so a span covers hooks and result capping too.
func traceTools(tools []fantasy.AgentTool) []fantasy.AgentTool {
	out := make([]fantasy.AgentTool, len(tools))
	for i, tool := range tools {
		out[i] = tracingTool{AgentTool: tool}
	}
	return out
}
