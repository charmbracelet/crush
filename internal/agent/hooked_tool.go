package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// hookedTool wraps a fantasy.AgentTool to run PreToolUse hooks before the
// inner tool and PostToolUse or PostToolUseFailure hooks after it. The
// plugins get a call before the PreToolUse hooks, so that those, which are the
// user's own, judge what is really going to run. Of how it went they hear
// after the hooks.
type hookedTool struct {
	inner   fantasy.AgentTool
	runner  *hooks.Runner
	plugins *lua.Manager
	// set is what the agent has that the tool is for, nil if it does not
	// matter. While a plugin's tool runs, the plugin can use no more.
	set *toolset
	// changedBy is the plugin that calls the tool with another input than the
	// model did, if one does.
	changedBy string
}

func newHookedTool(inner fantasy.AgentTool, runner *hooks.Runner) *hookedTool {
	return &hookedTool{inner: inner, runner: runner}
}

// wrapToolsWithHooks returns a tool slice with each entry wrapped in a
// hookedTool. Returns the original slice unchanged when there are neither
// hooks nor plugins. Subagent tools are wrapped too: a guard hook is a policy
// about the tool, not about which agent calls it.
func wrapToolsWithHooks(tools []fantasy.AgentTool, runner *hooks.Runner, plugins *lua.Manager) []fantasy.AgentTool {
	if runner == nil && plugins == nil {
		return tools
	}
	out := make([]fantasy.AgentTool, len(tools))
	for i, tool := range tools {
		out[i] = &hookedTool{inner: tool, runner: runner, plugins: plugins}
	}
	return out
}

func (h *hookedTool) Info() fantasy.ToolInfo {
	return h.inner.Info()
}

// MCP returns the name of the MCP server that the tool is from, "" for none.
func (h *hookedTool) MCP() string {
	if tool, ok := h.inner.(interface{ MCP() string }); ok {
		return tool.MCP()
	}
	return ""
}

func (h *hookedTool) ProviderOptions() fantasy.ProviderOptions {
	return h.inner.ProviderOptions()
}

func (h *hookedTool) SetProviderOptions(opts fantasy.ProviderOptions) {
	h.inner.SetProviderOptions(opts)
}

func (h *hookedTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	if h.guarded(call.Name) {
		if err := tools.CheckFields(call.Input, h.inner.Info().Parameters); err != nil {
			return fantasy.NewTextErrorResponse(fmt.Sprintf("%s: %s", call.Name, err)), nil
		}
	}
	inner := h.inner
	if noted, ok := inner.(*notedTool); ok {
		inner = noted.inner
	}
	own, isPlugins := inner.(*tools.LuaTool)
	if isPlugins {
		// If it does not fit, the tool says so.
		if fitted, err := own.Fit(call.Input); err == nil {
			call.Input = fitted
		}
	}

	asked, err := askBeforeTool(ctx, h.plugins, &call)
	if err != nil {
		return fantasy.ToolResponse{}, err
	}
	changes := h.pluginChanges(asked, call.Input)
	if asked.Denied() {
		return blockedToolResponse(asked.Event, changes), nil
	}

	ev := hooks.Event{
		Name:      hooks.EventPreToolUse,
		SessionID: tools.GetSessionFromContext(ctx),
		Tool:      &hooks.ToolCall{ID: call.ID, Name: call.Name, Input: call.Input},
	}
	pre := h.runner.Run(ctx, ev)
	if pre.Blocked() {
		reason := fmt.Sprintf("Tool call blocked by hook. Reason: %s", pre.Reason)
		if pre.Halt {
			reason = fmt.Sprintf("Turn halted by hook. Reason: %s", pre.Reason)
		}
		resp := fantasy.NewTextErrorResponse(joinNonEmpty(reason, asked.Notes()...))
		// Halt ends the whole turn; a plain deny only blocks this tool
		// call so the model can see the error and try something else.
		resp.StopTurn = pre.Halt
		resp.Metadata = mergeHookMetadata("", changes, pre)
		return resp, nil
	}
	if pre.UpdatedInput != "" {
		call.Input = pre.UpdatedInput
	}
	if err := askAgain(ctx, asked, call); err != nil {
		return fantasy.ToolResponse{}, err
	}
	if asked.Denied() {
		return blockedToolResponse(asked.Event, changes, pre), nil
	}
	ev.Tool.Input = call.Input
	// An explicit allow from a hook pre-approves the permission prompt for
	// this tool call. Silence falls through to the normal permission flow.
	if pre.Decision == hooks.DecisionAllow || asked.Allowed() {
		ctx = permission.WithHookApproval(ctx, call.ID)
	}
	ctx, explainDenial := explainable(ctx)
	clock := clockOf(ctx, call.ID)

	runCtx := ctx
	if isPlugins && h.set != nil {
		runCtx = lua.WithCaller(ctx, h.set)
	}
	resp, err := h.inner.Run(runCtx, call)
	ran := time.Since(*clock.began.Load())
	explainDenial(&resp)

	ev = postToolEvent(ev, resp, err)
	post := h.runner.Run(ctx, ev)
	if post.UpdatedOutput != "" && ev.Name == hooks.EventPostToolUse {
		resp.Content = post.UpdatedOutput
	}
	resp.StopTurn = resp.StopTurn || post.Halt
	notes := append(asked.Notes(), tellAfterTool(ctx, h.plugins, call, ran, &resp, err)...)
	resp.Metadata = mergeHookMetadata(resp.Metadata, changes, pre, post)
	if err != nil {
		// A Go error aborts the run, so there is no result to carry
		// feedback to the model.
		return resp, err
	}

	// A post hook that blocks cannot undo the call, so its reason is
	// handed to the model as feedback instead, as in Claude Code.
	feedback := []string{pre.Context, post.Context}
	if post.Blocked() && post.Reason != "" {
		feedback = append(feedback, "Hook feedback: "+post.Reason)
	}
	resp.Content = joinNonEmpty(resp.Content, append(feedback, notes...)...)
	return resp, nil
}

// guarded reports whether hooks or plugins look at the input of calls.
func (h *hookedTool) guarded(name string) bool {
	return h.plugins.HandlesEvent(lua.EventPreToolUse) || h.plugins.HandlesEvent(lua.EventPostToolUse) || h.runner.Watches(name)
}

// pluginChanges says for the chat which plugins changed the input of a call,
// the way it does for hooks.
func (h *hookedTool) pluginChanges(asked *lua.Round, input string) hooks.AggregateResult {
	names := asked.Changed
	if h.changedBy != "" {
		names = append([]string{h.changedBy}, names...)
	}
	changes := hooks.AggregateResult{HookCount: len(names), UpdatedInput: input}
	for _, name := range names {
		changes.Hooks = append(changes.Hooks, hooks.HookInfo{
			Name:         name,
			Event:        hooks.EventPreToolUse,
			Decision:     hooks.DecisionNone.String(),
			InputRewrite: true,
		})
	}
	return changes
}

// postToolEvent turns the PreToolUse event into the one describing how
// the call ended. A Go error and an error response both count as a
// failure, as in Claude Code, so PostToolUse only ever sees output the
// model will treat as a success.
func postToolEvent(ev hooks.Event, resp fantasy.ToolResponse, err error) hooks.Event {
	switch {
	case err != nil:
		ev.Name, ev.Error = hooks.EventPostToolUseFailure, err.Error()
	case resp.IsError:
		ev.Name, ev.Error = hooks.EventPostToolUseFailure, resp.Content
	default:
		ev.Name, ev.ToolResponse = hooks.EventPostToolUse, new(resp.Content)
	}
	return ev
}

// joinNonEmpty appends the non-empty parts to content, one per line.
func joinNonEmpty(content string, parts ...string) string {
	for _, p := range parts {
		if p == "" {
			continue
		}
		if content != "" {
			content += "\n"
		}
		content += p
	}
	return content
}

// mergeHookMetadata injects the combined hook metadata for the given
// results into existing tool metadata under the "hook" key. Results
// with no hooks are skipped; when nothing ran, existing is returned
// unchanged.
func mergeHookMetadata(existing string, results ...hooks.AggregateResult) string {
	results = slices.DeleteFunc(results, func(r hooks.AggregateResult) bool { return r.HookCount == 0 })
	if len(results) == 0 {
		return existing
	}
	var meta hooks.HookMetadata
	var decision hooks.Decision
	// If the tool is a plugin's and ran the one that it took the place of,
	// that may have had hooks of its own.
	if json.Unmarshal([]byte(gjson.Get(existing, "hook").Raw), &meta) == nil {
		for _, d := range []hooks.Decision{hooks.DecisionAllow, hooks.DecisionDeny} {
			if meta.Decision == d.String() {
				decision = d
			}
		}
	}
	for _, r := range results {
		meta.HookCount += r.HookCount
		meta.Hooks = append(meta.Hooks, r.Hooks...)
		meta.Halt = meta.Halt || r.Halt
		meta.InputRewrite = meta.InputRewrite || r.UpdatedInput != ""
		meta.OutputRewrite = meta.OutputRewrite || r.UpdatedOutput != ""
		// Decisions are ordered none < allow < deny, so the strongest wins.
		decision = max(decision, r.Decision)
		meta.Reason = strings.TrimSpace(meta.Reason + "\n" + r.Reason)
	}
	meta.Decision = decision.String()
	data, err := json.Marshal(meta)
	if err != nil {
		return existing
	}
	if existing == "" {
		existing = "{}"
	}
	merged, err := sjson.SetRaw(existing, "hook", string(data))
	if err != nil {
		return existing
	}
	return merged
}
