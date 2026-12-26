package agent

import (
	"context"
	"sync/atomic"
	"time"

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
	clock := &toolClock{callID: call.ID, onStart: t.onStart}
	clock.start()
	ctx = context.WithValue(ctx, toolClockKey{}, clock)
	ctx = permission.WithPromptGranted(ctx, clock.start)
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

type toolClockKey struct{}

// toolClock knows when a tool call began running.
type toolClock struct {
	callID  string
	onStart func(callID string)
	began   atomic.Pointer[time.Time]
}

// start says that the call begins running now, whatever it was said before.
func (c *toolClock) start() {
	c.began.Store(new(time.Now()))
	c.onStart(c.callID)
}

// clockOf returns the clock of a tool call that runs with ctx. A call outside
// of a turn, whose start nobody asked for, gets one that starts now.
func clockOf(ctx context.Context, callID string) *toolClock {
	if clock, ok := ctx.Value(toolClockKey{}).(*toolClock); ok && clock.callID == callID {
		return clock
	}
	clock := &toolClock{callID: callID, onStart: func(string) {}}
	clock.start()
	return clock
}
