package agent

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"charm.land/fantasy"
	"go.opentelemetry.io/otel/trace"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/tracing"
)

// subAgentBackgroundAfter is how long a blocking subagent tool call runs in
// the foreground before it is moved to the background, mirroring the bash
// tool's auto-background threshold.
const subAgentBackgroundAfter = 60 * time.Second

// AgentBackgroundMetadata names a blocking subagent in its tool result:
// handed off to the background (Backgrounded) or stopped early but still
// continuable by label (ReadOnly records a plan-mode subagent). The parent
// transcript carries it so agent_status, agent_send, and a restart can reach
// the subagent again.
type AgentBackgroundMetadata struct {
	Label        string `json:"label"`
	Backgrounded bool   `json:"backgrounded"`
	Access       string `json:"access,omitempty"`
	Task         string `json:"task,omitempty"`
	ReadOnly     bool   `json:"read_only,omitempty"`
}

// backgroundLabel labels an auto-backgrounded subagent after its tool call.
func backgroundLabel(toolName, callID string) string {
	prefix := "agent"
	if toolName == tools.AgenticFetchToolName {
		prefix = "search"
	}
	id := callID
	if i := strings.LastIndexAny(id, "_-"); i >= 0 && i+1 < len(id) {
		id = id[i+1:]
	}
	if len(id) > 6 {
		id = id[len(id)-6:]
	}
	if id == "" {
		id = fmt.Sprintf("%d", time.Now().UnixNano()%1_000_000)
	}
	return prefix + "-" + id
}

// runSubAgentMaybeBackground runs a blocking subagent tool call, but moves it
// to the background if it outruns the threshold. A headless run has no later
// turn to deliver a report into, so there the call always blocks, exactly as
// before. In an interactive run a long call is handed to the dispatch
// registry: the tool returns a notice, the result arrives later as a report,
// and agent_status, agent_send, and agent_stop can reach it meanwhile.
func (c *coordinator) runSubAgentMaybeBackground(
	ctx context.Context,
	toolName string,
	params subAgentParams,
) (fantasy.ToolResponse, error) {
	params.Access = accessOrRead(params.Access)
	if !c.isInteractive() {
		return c.runSubAgent(ctx, params)
	}

	label := c.names.name(backgroundLabel(toolName, params.ToolCallID))
	params.Label = label
	childSessionID := c.sessions.CreateAgentToolSessionID(params.AgentMessageID, params.ToolCallID)
	entry := newDispatchedAgent(label, params.Access, childSessionID, params.SessionID, params.Agent)
	// The subagent's runs trace under the caller's conversation and nest
	// beneath the dispatching span, so a tracing back end files them with
	// the run that asked for them.
	entry.conversation = tracing.ConversationID(ctx)
	if entry.conversation == "" {
		entry.conversation = params.SessionID
	}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		entry.parentSpan = &sc
	}

	// The background goroutine rolls the child's cost up itself, as a
	// dispatched subagent does, so the synchronous rollup is turned off.
	params.SkipCostRollup = true
	params.ConversationID = entry.conversation

	key := dispatchKey(params.SessionID, label)
	c.dispatchMu.Lock()
	c.dispatched.Set(key, entry)
	runCtx, gen, _ := entry.claim()
	done := entry.runInline(gen)
	c.dispatchMu.Unlock()

	// Whether the parent can continue this subagent, set by the run and read
	// when an inline result is taken.
	var continuable atomic.Bool
	c.runDispatched(runCtx, entry, gen, func(ctx context.Context) (fantasy.ToolResponse, error) {
		run, err := c.runSubAgentWithOutcome(ctx, params)
		continuable.Store(run.continuable)
		return run.resp, err
	})

	// A foreground result the parent cannot continue leaves nothing in the
	// registry. A step-limited or looping subagent keeps its entry so the
	// parent can continue it with agent_send.
	takeInline := func() (fantasy.ToolResponse, error) {
		resp, err := entry.result()
		c.dispatchMu.Lock()
		if current, ok := c.dispatched.Get(key); ok && current == entry && !continuable.Load() {
			c.dispatched.Del(key)
		}
		c.dispatchMu.Unlock()
		return resp, err
	}

	timer := time.NewTimer(c.backgroundAfter)
	defer timer.Stop()

	select {
	case <-done:
		return takeInline()
	case <-timer.C:
		if !entry.detach(gen) {
			return takeInline()
		}
		return backgroundNotice(label, params.Access, params.ReadOnly, params.Prompt, c.backgroundAfter), nil
	case <-ctx.Done():
		// Cancelled before the handoff: stop it and surface the
		// cancellation, as a blocking call would; no report is written.
		entry.stop("the parent turn was cancelled")
		<-done
		takeInline()
		return fantasy.ToolResponse{}, ctx.Err()
	}
}

// backgroundNotice is what the model gets when a subagent is moved to the
// background. It names the label so the model can follow up on it.
func backgroundNotice(label, access string, readOnly bool, prompt string, after time.Duration) fantasy.ToolResponse {
	notice := fmt.Sprintf(
		"Still working after %s, so this subagent moved to the background as %q. "+
			"Its report arrives under that label when it finishes and wakes you, so carry on "+
			"with anything that does not need it, then end your turn. Do not sleep or check "+
			"%s to wait for it. Steer it with %s, or stop it with %s.",
		after, label, AgentStatusToolName, AgentSendToolName, AgentStopToolName,
	)
	return fantasy.WithResponseMetadata(
		fantasy.NewTextResponse(notice),
		AgentBackgroundMetadata{
			Label:        label,
			Backgrounded: true,
			Access:       access,
			Task:         prompt,
			ReadOnly:     readOnly,
		},
	)
}
