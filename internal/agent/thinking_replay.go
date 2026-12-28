package agent

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/csync"
)

// thinkingReplaySessions holds the sessions whose stored reasoning the
// provider refused. Their requests drop earlier reasoning up front instead of
// failing once per request.
var thinkingReplaySessions = csync.NewMap[string, struct{}]()

// thinkingReplayModel recovers a session whose stored reasoning the provider
// no longer accepts. Anthropic binds a thinking block's signature to the
// system prompt, tool list, and blocks that preceded it, so a changed MCP
// tool set or a reasoning block that was never stored makes every replay of
// the history fail with a 400, and retrying sends the same history. On that
// error the request is made again without the reasoning of earlier turns,
// which the provider ignores anyway, and the session is remembered so later
// requests skip the failed attempt. If the provider refuses that as well, as
// when a plugin changes each request of a turn in another way, the request is
// made without any reasoning. The model then loses its train of thought, but
// the turn goes on.
type thinkingReplayModel struct {
	fantasy.LanguageModel
}

func newThinkingReplayModel(m fantasy.LanguageModel) fantasy.LanguageModel {
	if m == nil {
		return nil
	}
	return thinkingReplayModel{LanguageModel: m}
}

// Generate implements [fantasy.LanguageModel].
func (m thinkingReplayModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	call = stripKnownSession(ctx, call)
	resp, err := m.LanguageModel.Generate(ctx, call)
	if err != nil {
		if stripped, ok := withoutRefusedReasoning(ctx, call, err); ok {
			return m.Generate(ctx, stripped)
		}
	}
	return resp, err
}

// Stream implements [fantasy.LanguageModel].
func (m thinkingReplayModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	call = stripKnownSession(ctx, call)
	inner, err := m.LanguageModel.Stream(ctx, call)
	if err != nil {
		if stripped, ok := withoutRefusedReasoning(ctx, call, err); ok {
			return m.Stream(ctx, stripped)
		}
		return nil, err
	}
	return func(yield func(fantasy.StreamPart) bool) {
		var retry *fantasy.Call
		started := false
		inner(func(part fantasy.StreamPart) bool {
			if part.Type == fantasy.StreamPartTypeError && !started {
				if stripped, ok := withoutRefusedReasoning(ctx, call, part.Error); ok {
					retry = &stripped
					return false
				}
			}
			started = started || part.Type != fantasy.StreamPartTypeWarnings
			return yield(part)
		})
		if retry == nil {
			return
		}
		again, err := m.Stream(ctx, *retry)
		if err != nil {
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: err})
			return
		}
		again(yield)
	}, nil
}

func stripKnownSession(ctx context.Context, call fantasy.Call) fantasy.Call {
	if _, ok := thinkingReplaySessions.Get(tools.GetSessionFromContext(ctx)); ok {
		call, _ = stripPriorReasoning(call)
	}
	return call
}

// withoutRefusedReasoning returns call minus the reasoning of earlier turns,
// or all reasoning if there is none of those, when err says the provider
// refused replayed reasoning and there was some to drop. It remembers the
// session so its later requests leave out the reasoning of earlier turns.
func withoutRefusedReasoning(ctx context.Context, call fantasy.Call, err error) (fantasy.Call, bool) {
	if !isThinkingReplayError(err) {
		return call, false
	}
	stripped, ok := stripPriorReasoning(call)
	if !ok {
		stripped, ok = stripReasoning(call, func(int, fantasy.Message) bool { return true })
	}
	if !ok {
		return call, false
	}
	if sessionID := tools.GetSessionFromContext(ctx); sessionID != "" {
		thinkingReplaySessions.Set(sessionID, struct{}{})
	}
	slog.Warn("Provider rejected replayed reasoning, retrying without it", "error", err)
	return stripped, true
}

// stripPriorReasoning drops the reasoning of every turn before the latest
// one and reports whether there was any. A user message that follows tool
// results does not start a turn: the provider merges it into the same user
// message as the results, so the tool loop before it is still in progress.
// That loop, and a final assistant message that calls tools, keep their
// reasoning because the provider requires it to stay intact.
func stripPriorReasoning(call fantasy.Call) (fantasy.Call, bool) {
	lastUser, lastAssistant := -1, -1
	for i, msg := range call.Prompt {
		switch {
		case msg.Role == fantasy.MessageRoleUser && (i == 0 || call.Prompt[i-1].Role != fantasy.MessageRoleTool):
			lastUser = i
		case msg.Role == fantasy.MessageRoleAssistant:
			lastAssistant = i
		}
	}
	return stripReasoning(call, func(i int, msg fantasy.Message) bool {
		return i < lastUser && (i != lastAssistant || !hasToolCall(msg))
	})
}

// stripReasoning drops the reasoning of the assistant messages that drop
// picks and reports whether there was any.
func stripReasoning(call fantasy.Call, drop func(i int, msg fantasy.Message) bool) (fantasy.Call, bool) {
	stripped := make(fantasy.Prompt, 0, len(call.Prompt))
	dropped := false
	for i, msg := range call.Prompt {
		if msg.Role == fantasy.MessageRoleAssistant && drop(i, msg) {
			kept := slices.DeleteFunc(slices.Clone(msg.Content), func(part fantasy.MessagePart) bool {
				return part.GetType() == fantasy.ContentTypeReasoning
			})
			if len(kept) != len(msg.Content) {
				dropped = true
				if len(kept) == 0 {
					continue
				}
				msg.Content = kept
			}
		}
		stripped = append(stripped, msg)
	}
	if !dropped {
		return call, false
	}
	call.Prompt = stripped
	return call, true
}

func hasToolCall(msg fantasy.Message) bool {
	return slices.ContainsFunc(msg.Content, func(part fantasy.MessagePart) bool {
		return part.GetType() == fantasy.ContentTypeToolCall
	})
}

func isThinkingReplayError(err error) bool {
	var providerErr *fantasy.ProviderError
	if !errors.As(err, &providerErr) || providerErr.StatusCode != http.StatusBadRequest {
		return false
	}
	msg := strings.ToLower(providerErr.Message)
	return strings.Contains(msg, "thinking") &&
		(strings.Contains(msg, "signature") || strings.Contains(msg, "cannot be modified"))
}
