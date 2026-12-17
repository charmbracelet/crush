package agent

import (
	"context"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/permission"
)

// startReportingTool tells onStart when a call's clock starts and onQueue
// when it stops: the clock starts when fantasy runs the call, when a
// permission prompt it waits on is announced, and again when that prompt is
// granted; it stops when the call has to wait for the prompts of earlier
// calls. A call is therefore timed neither while it queues nor while it
// waits for approval.
type startReportingTool struct {
	fantasy.AgentTool
	onStart func(callID string)
	onQueue func(callID string)
}

func (t *startReportingTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	t.onStart(call.ID)
	ctx = permission.WithPromptQueued(ctx, func() { t.onQueue(call.ID) })
	ctx = permission.WithPromptShown(ctx, func() { t.onStart(call.ID) })
	ctx = permission.WithPromptGranted(ctx, func() { t.onStart(call.ID) })
	return t.AgentTool.Run(ctx, call)
}

// reportToolStarts wraps each tool so onStart hears when its calls begin
// running and onQueue when one is held back behind earlier prompts.
func reportToolStarts(agentTools []fantasy.AgentTool, onStart, onQueue func(callID string)) []fantasy.AgentTool {
	out := make([]fantasy.AgentTool, len(agentTools))
	for i, tool := range agentTools {
		out[i] = &startReportingTool{AgentTool: tool, onStart: onStart, onQueue: onQueue}
	}
	return out
}
