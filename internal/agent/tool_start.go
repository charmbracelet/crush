package agent

import (
	"context"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/permission"
)

// startReportingTool tells onStart when a call begins running: when fantasy
// runs it, and again when a permission prompt it waited on is granted, so
// its duration covers neither queueing nor the wait for approval.
type startReportingTool struct {
	fantasy.AgentTool
	onStart func(callID string)
}

func (t *startReportingTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	t.onStart(call.ID)
	ctx = permission.WithPromptGranted(ctx, func() { t.onStart(call.ID) })
	return t.AgentTool.Run(ctx, call)
}

// reportToolStarts wraps each tool so onStart hears when its calls begin
// running.
func reportToolStarts(agentTools []fantasy.AgentTool, onStart func(callID string)) []fantasy.AgentTool {
	out := make([]fantasy.AgentTool, len(agentTools))
	for i, tool := range agentTools {
		out[i] = &startReportingTool{AgentTool: tool, onStart: onStart}
	}
	return out
}
