package agent

import (
	"context"
	"encoding/json"

	"charm.land/fantasy"
)

// toolCallFinishModel reports a streamed step that requested tools as a
// tool-calls step. Many OpenAI-compatible upstreams (OpenRouter routes to
// dozens) end a tool turn with finish_reason "stop" instead of "tool_calls".
// fantasy only runs tools and loops back to the model on an explicit
// tool-calls finish, so such a step records its calls, runs none of them,
// and the turn silently ends mid-task. A step whose call arguments are not
// complete JSON may have been cut off mid-call, so it is left as reported
// rather than running truncated input.
type toolCallFinishModel struct {
	fantasy.LanguageModel
}

func newToolCallFinishModel(m fantasy.LanguageModel) fantasy.LanguageModel {
	if m == nil {
		return nil
	}
	return toolCallFinishModel{LanguageModel: m}
}

// Stream implements [fantasy.LanguageModel].
func (m toolCallFinishModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	inner, err := m.LanguageModel.Stream(ctx, call)
	if err != nil {
		return nil, err
	}
	return func(yield func(fantasy.StreamPart) bool) {
		requestedTools, badArgs := false, false
		inner(func(part fantasy.StreamPart) bool {
			switch {
			case part.Type == fantasy.StreamPartTypeToolCall && !part.ProviderExecuted:
				requestedTools = true
				badArgs = badArgs || !json.Valid([]byte(part.ToolCallInput))
			case part.Type == fantasy.StreamPartTypeFinish && requestedTools && !badArgs && part.FinishReason == fantasy.FinishReasonStop:
				part.FinishReason = fantasy.FinishReasonToolCalls
			}
			return yield(part)
		})
	}, nil
}
