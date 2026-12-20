package agent

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/csync"
)

// thinkingReplaySessions remembers sessions whose stored reasoning was
// refused, so later requests drop earlier reasoning up front.
var thinkingReplaySessions = csync.NewMap[string, struct{}]()

// thinkingReplayModel recovers a session whose stored reasoning the provider
// no longer accepts. Anthropic binds a thinking block's signature to the
// system prompt, tool list and preceding blocks, so a changed MCP tool set or
// a reasoning block that was never stored makes every replay of the history
// fail with a 400. On that error the request is made once more without the
// reasoning of earlier turns, which the provider ignores anyway, and the
// session is remembered so later requests skip the failed attempt.
type thinkingReplayModel struct{ next fantasy.Model }

func newThinkingReplayModel(m fantasy.Model) fantasy.Model {
	if m == nil {
		return nil
	}
	return thinkingReplayModel{next: m}
}

func (m thinkingReplayModel) Unwrap() fantasy.Model { return m.next }

// thinkingReplayRetry retries a rejected request once, without the reasoning
// of earlier turns.
var thinkingReplayRetry = fantasy.WithRetry(fantasy.RetryPolicy{
	Attempts: 2,
	OnRetry: func(ctx context.Context, r fantasy.Retry) *fantasy.Request {
		if !isThinkingReplayError(r.Err) {
			return nil
		}
		stripped, ok := stripPriorReasoning(r.Request)
		if !ok {
			return nil
		}
		if id := tools.GetSessionFromContext(ctx); id != "" {
			thinkingReplaySessions.Set(id, struct{}{})
		}
		slog.Warn("Provider rejected replayed reasoning, retrying without it", "error", r.Err)
		return stripped
	},
})

// Stream implements [fantasy.Model].
func (m thinkingReplayModel) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	if _, ok := thinkingReplaySessions.Get(tools.GetSessionFromContext(ctx)); ok {
		if stripped, ok := stripPriorReasoning(req); ok {
			req = stripped
		}
	}
	return thinkingReplayRetry(m.next).Stream(ctx, req)
}

// stripPriorReasoning drops the reasoning of every turn before the latest one
// and reports whether there was any. A user message after tool results
// continues the same turn, and a final assistant message that calls tools
// keeps its reasoning: the provider requires both intact.
func stripPriorReasoning(req *fantasy.Request) (*fantasy.Request, bool) {
	msgs := req.Messages
	lastUser, lastAssistant := -1, -1
	for i, msg := range msgs {
		switch {
		case msg.Role == fantasy.RoleUser && (i == 0 || msgs[i-1].Role != fantasy.RoleTool):
			lastUser = i
		case msg.Role == fantasy.RoleAssistant:
			lastAssistant = i
		}
	}
	stripped := make([]fantasy.Message, 0, len(msgs))
	dropped := false
	for i, msg := range msgs {
		if i < lastUser && msg.Role == fantasy.RoleAssistant && (i != lastAssistant ||
			!slices.ContainsFunc(msg.Parts, func(p fantasy.Part) bool { return p.Kind == fantasy.PartToolCall })) {
			kept := slices.DeleteFunc(slices.Clone(msg.Parts), func(p fantasy.Part) bool {
				return p.Kind == fantasy.PartReasoning
			})
			if len(kept) != len(msg.Parts) {
				dropped = true
				if len(kept) == 0 {
					continue
				}
				msg.Parts = kept
			}
		}
		stripped = append(stripped, msg)
	}
	if !dropped {
		return req, false
	}
	out := req.Clone()
	out.Messages = stripped
	return out, true
}

// isThinkingReplayError reports a provider refusal of replayed reasoning. v2
// adapters classify it as ErrReasoningRejected; Bedrock and Vertex paths that
// do not are matched by their 400 body.
func isThinkingReplayError(err error) bool {
	if errors.Is(err, fantasy.ErrReasoningRejected) {
		return true
	}
	fe, ok := errors.AsType[*fantasy.Error](err)
	if !ok || fe.Status != http.StatusBadRequest {
		return false
	}
	msg := strings.ToLower(fe.Message)
	return strings.Contains(msg, "thinking") &&
		(strings.Contains(msg, "signature") || strings.Contains(msg, "cannot be modified"))
}
