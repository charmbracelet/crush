package agent

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"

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

// resultText joins the text parts of a result.
func resultText(res fantasyagent.Result) string { return tools.ResultText(res) }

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
// running, and returns the calls of the step to run early: when the tool
// runs, and again when a permission prompt it waited on is granted, so its
// duration covers neither queueing nor the wait for approval.
func reportToolStarts(agentTools []fantasyagent.Tool, onStart func(callID string)) ([]fantasyagent.Tool, *earlyCalls) {
	early := &earlyCalls{tools: map[string]fantasyagent.RunFunc{}}
	out := make([]fantasyagent.Tool, len(agentTools))
	for i, tool := range agentTools {
		out[i] = tool.With(func(next fantasyagent.RunFunc) fantasyagent.RunFunc {
			run := func(ctx context.Context, call fantasy.ToolCall) (fantasyagent.Result, error) {
				onStart(call.ID)
				ctx = permission.WithPromptGranted(ctx, func() { onStart(call.ID) })
				return next(ctx, call)
			}
			switch tool.Name {
			case AgentSendToolName, AgentStatusToolName, AgentStopToolName:
				early.tools[tool.Name] = run
			}
			return func(ctx context.Context, call fantasy.ToolCall) (fantasyagent.Result, error) {
				if tool.Name == tools.BashToolName {
					early.start(ctx)
				}
				if result := early.result(call.ID); result != nil {
					return result()
				}
				return run(ctx, call)
			}
		})
	}
	return out, early
}

// earlyCalls are a step's calls to running subagents. They start along with
// the first bash command, which would hold them up otherwise.
type earlyCalls struct {
	tools map[string]fantasyagent.RunFunc

	mu      sync.Mutex
	pending []fantasy.ToolCall
	results map[string]func() (fantasyagent.Result, error)
}

// add notes a call of the step, before any of them runs.
func (e *earlyCalls) add(call fantasy.ToolCall) {
	if e == nil || e.tools[call.Name] == nil {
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
		var resp fantasyagent.Result
		var err error
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() {
				if r := recover(); r != nil {
					resp, err = textErrorResult(fmt.Sprintf("tool %q panicked: %v\n\n%s", call.Name, r, debug.Stack()))
				}
			}()
			resp, err = e.tools[call.Name](callContext{ctx, call}, call)
		}()
		if e.results == nil {
			e.results = map[string]func() (fantasyagent.Result, error){}
		}
		e.results[call.ID] = func() (fantasyagent.Result, error) {
			<-done
			return resp, err
		}
	}
	e.pending = nil
}

// callContext is the context of another tool call, showing call in its place.
type callContext struct {
	context.Context
	call fantasy.ToolCall
}

func (c callContext) Value(key any) any {
	value := c.Context.Value(key)
	if _, ok := value.(fantasy.ToolCall); ok {
		return c.call
	}
	return value
}

// result returns the outcome of a call that started early, or nil after
// which the call is the caller's to run.
func (e *earlyCalls) result(callID string) func() (fantasyagent.Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if result, ok := e.results[callID]; ok {
		return result
	}
	for i, call := range e.pending {
		if call.ID == callID {
			e.pending = append(e.pending[:i:i], e.pending[i+1:]...)
			break
		}
	}
	return nil
}
