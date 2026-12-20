package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/tidwall/sjson"
)

// wrapToolsWithHooks returns a tool slice with each entry wrapped so
// PreToolUse hooks run before the inner tool and PostToolUse or
// PostToolUseFailure hooks after it. Returns the original slice unchanged when
// runner is nil. Subagent tools are wrapped too: a guard hook is a policy
// about the tool, not about which agent calls it.
func wrapToolsWithHooks(tools []fantasyagent.Tool, runner *hooks.Runner) []fantasyagent.Tool {
	if runner == nil {
		return tools
	}
	out := make([]fantasyagent.Tool, len(tools))
	for i, tool := range tools {
		out[i] = tool.With(func(next fantasyagent.RunFunc) fantasyagent.RunFunc {
			return func(ctx context.Context, call fantasy.ToolCall) (fantasyagent.Result, error) {
				return runHooked(ctx, next, call, runner)
			}
		})
	}
	return out
}

// runHooked runs one tool call bracketed by the lifecycle hooks.
func runHooked(ctx context.Context, inner fantasyagent.RunFunc, call fantasy.ToolCall, runner *hooks.Runner) (fantasyagent.Result, error) {
	ev := hooks.Event{
		Name:      hooks.EventPreToolUse,
		SessionID: tools.GetSessionFromContext(ctx),
		Tool:      &hooks.ToolCall{ID: call.ID, Name: call.Name, Input: string(call.Input)},
	}

	pre := runner.Run(ctx, ev)
	if pre.Blocked() {
		reason := fmt.Sprintf("Tool call blocked by hook. Reason: %s", pre.Reason)
		if pre.Halt {
			reason = fmt.Sprintf("Turn halted by hook. Reason: %s", pre.Reason)
		}
		res := fantasyagent.Text(reason)
		res = withHookMetadata(res, "", pre)
		// Halt ends the whole turn; a plain deny only blocks this tool call
		// so the model can see the error and try something else.
		if pre.Halt {
			return res, fmt.Errorf("%w: %s", fantasyagent.ErrHalt, reason)
		}
		return res, fmt.Errorf("%s", reason)
	}
	if pre.UpdatedInput != "" {
		call.Input = []byte(pre.UpdatedInput)
		ev.Tool.Input = pre.UpdatedInput
	}
	// An explicit allow from a hook pre-approves the permission prompt for
	// this tool call. Silence falls through to the normal permission flow.
	if pre.Decision == hooks.DecisionAllow {
		ctx = permission.WithHookApproval(ctx, call.ID)
	}

	res, err := inner(ctx, call)

	text := resultText(res)
	ev = postToolEvent(ev, text, err)
	post := runner.Run(ctx, ev)
	if post.UpdatedOutput != "" && ev.Name == hooks.EventPostToolUse {
		res.Parts = replaceResultText(res.Parts, post.UpdatedOutput)
	}
	if post.Halt {
		res.Halt = true
	}
	res = withHookMetadata(res, resultMeta(res), pre, post)

	// A post hook that blocks cannot undo the call, so its reason is
	// handed to the model as feedback instead, as in Claude Code. This
	// also applies when the tool failed: its error result still reaches
	// the model, so the hook's context does too.
	feedback := []string{pre.Context, post.Context}
	if post.Blocked() && post.Reason != "" {
		feedback = append(feedback, "Hook feedback: "+post.Reason)
	}
	if text := joinNonEmpty(resultText(res), feedback...); text != resultText(res) {
		res.Parts = replaceResultText(res.Parts, text)
	}
	return res, err
}

// postToolEvent turns the PreToolUse event into the one describing how
// the call ended. A Go error and an error result both count as a failure, as
// in Claude Code, so PostToolUse only ever sees output the model will treat
// as a success.
func postToolEvent(ev hooks.Event, text string, err error) hooks.Event {
	switch {
	case err != nil:
		ev.Name, ev.Error = hooks.EventPostToolUseFailure, err.Error()
	case toolResultIsError(text, err):
		ev.Name, ev.Error = hooks.EventPostToolUseFailure, text
	default:
		ev.Name, ev.ToolResponse = hooks.EventPostToolUse, new(text)
	}
	return ev
}

// toolResultIsError reports whether a result text marks an error result.
func toolResultIsError(text string, err error) bool {
	return err != nil && strings.TrimSpace(text) != ""
}

// replaceResultText replaces every text part with one holding text, keeping
// the other parts.
func replaceResultText(parts []fantasy.Part, text string) []fantasy.Part {
	out := make([]fantasy.Part, 0, len(parts))
	for _, p := range parts {
		if p.Kind != fantasy.PartText {
			out = append(out, p)
		}
	}
	if text != "" {
		out = append(out, fantasy.TextPart(text))
	}
	return out
}

// resultText joins the text parts of a result.
func resultText(res fantasyagent.Result) string {
	var b strings.Builder
	for _, p := range res.Parts {
		if p.Kind == fantasy.PartText {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// resultMeta returns a result's metadata string.
func resultMeta(res fantasyagent.Result) string {
	if s, ok := res.Meta.(string); ok {
		return s
	}
	return ""
}

// withHookMetadata injects the combined hook metadata for the given
// results into existing tool metadata under the "hook" key.
func withHookMetadata(res fantasyagent.Result, existing string, results ...hooks.AggregateResult) fantasyagent.Result {
	res.Meta = mergeHookMetadata(existing, results...)
	return res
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
	var meta hooks.HookMetadata
	var decision hooks.Decision
	for _, r := range results {
		if r.HookCount == 0 {
			continue
		}
		meta.HookCount += r.HookCount
		meta.Hooks = append(meta.Hooks, r.Hooks...)
		meta.Halt = meta.Halt || r.Halt
		meta.InputRewrite = meta.InputRewrite || r.UpdatedInput != ""
		meta.OutputRewrite = meta.OutputRewrite || r.UpdatedOutput != ""
		// Decisions are ordered none < allow < deny, so the strongest wins.
		decision = max(decision, r.Decision)
		meta.Reason = strings.TrimSpace(meta.Reason + "\n" + r.Reason)
	}
	if meta.HookCount == 0 {
		return existing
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
