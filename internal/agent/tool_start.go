package agent

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/permission"
)

// startReportingTool tells onStart when a call begins running: when fantasy
// runs it, and again when a permission prompt it waited on is granted, so
// its duration covers neither queueing nor the wait for approval.
type startReportingTool struct {
	fantasy.AgentTool
	onStart func(callID string)
	early   *earlyCalls
}

func (t *startReportingTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	if t.Info().Name == tools.BashToolName {
		t.early.start(ctx)
	}
	if result := t.early.result(call.ID); result != nil {
		return result()
	}
	return t.run(ctx, call)
}

func (t *startReportingTool) run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	t.onStart(call.ID)
	ctx = permission.WithPromptGranted(ctx, func() { t.onStart(call.ID) })
	return t.AgentTool.Run(ctx, call)
}

// reportToolStarts wraps each tool so onStart hears when its calls begin
// running, and returns the calls of the step to run early.
func reportToolStarts(agentTools []fantasy.AgentTool, onStart func(callID string)) ([]fantasy.AgentTool, *earlyCalls) {
	early := &earlyCalls{tools: map[string]*startReportingTool{}}
	out := make([]fantasy.AgentTool, len(agentTools))
	for i, tool := range agentTools {
		wrapped := &startReportingTool{AgentTool: tool, onStart: onStart, early: early}
		out[i] = wrapped
		switch name := tool.Info().Name; name {
		case AgentSendToolName, AgentStatusToolName, AgentStopToolName:
			early.tools[name] = wrapped
		}
	}
	return out, early
}

// earlyCalls are a step's calls to running subagents. They start along with
// the first bash command, which would hold them up otherwise.
type earlyCalls struct {
	tools map[string]*startReportingTool

	mu      sync.Mutex
	pending []fantasy.ToolCallContent
	results map[string]func() (fantasy.ToolResponse, error)
}

// add notes a call of the step, before any of them runs.
func (e *earlyCalls) add(call fantasy.ToolCallContent) {
	if e == nil || call.Invalid || e.tools[call.ToolName] == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pending = append(e.pending, call)
}

func (e *earlyCalls) start(ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, call := range e.pending {
		var resp fantasy.ToolResponse
		var err error
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() {
				if r := recover(); r != nil {
					resp = fantasy.NewTextErrorResponse(fmt.Sprintf("tool %q panicked: %v\n\n%s", call.ToolName, r, debug.Stack()))
				}
			}()
			resp, err = e.tools[call.ToolName].run(ctx, fantasy.ToolCall{ID: call.ToolCallID, Name: call.ToolName, Input: call.Input})
		}()
		if e.results == nil {
			e.results = map[string]func() (fantasy.ToolResponse, error){}
		}
		e.results[call.ToolCallID] = func() (fantasy.ToolResponse, error) {
			<-done
			return resp, err
		}
	}
	e.pending = nil
}

// result returns the outcome of a call that started early, or nil after
// which the call is the caller's to run.
func (e *earlyCalls) result(callID string) func() (fantasy.ToolResponse, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if result, ok := e.results[callID]; ok {
		return result
	}
	for i, call := range e.pending {
		if call.ToolCallID == callID {
			e.pending = append(e.pending[:i:i], e.pending[i+1:]...)
			break
		}
	}
	return nil
}
