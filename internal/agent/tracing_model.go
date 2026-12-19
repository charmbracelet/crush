package agent

import (
	"context"
	"strings"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/tracing"
)

// tracingModel gives each request to the model a span, with the text it
// replied, the tokens it used and the error that ended it. The request also
// carries the span's trace context, so a gateway in front of the model can
// tie what it spent to the step. It does nothing while tracing is off.
//
// Only Stream is traced. A Generate call, such as the one the cache warmer
// makes, is not wrapped: it is a warm-up rather than a step of the run.
type tracingModel struct {
	fantasy.LanguageModel
	// id is the model the provider was asked for, as the user names it.
	id string
}

func newTracingModel(m fantasy.LanguageModel, id string) fantasy.LanguageModel {
	if m == nil {
		return nil
	}
	return tracingModel{LanguageModel: m, id: id}
}

// Stream implements [fantasy.LanguageModel].
func (m tracingModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	// Not in a run, as when a session is titled: nothing to be a step of.
	tracer := tracing.FromRun(ctx)
	if !tracer.Enabled() {
		return m.LanguageModel.Stream(ctx, call)
	}
	ctx, step := tracer.StartStep(ctx, m.id)
	call.Headers = tracing.Inject(ctx, call.Headers)
	inner, err := m.LanguageModel.Stream(ctx, call)
	if err != nil {
		step.End(ctx, "", err)
		return nil, err
	}
	return func(yield func(fantasy.StreamPart) bool) {
		var text strings.Builder
		var usage fantasy.Usage
		var streamErr error
		inner(func(part fantasy.StreamPart) bool {
			switch part.Type {
			case fantasy.StreamPartTypeTextDelta:
				text.WriteString(part.Delta)
			case fantasy.StreamPartTypeFinish:
				usage = part.Usage
			case fantasy.StreamPartTypeError:
				streamErr = part.Error
			}
			return yield(part)
		})
		step.SetUsage(tracing.Usage{
			InputTokens:         usage.InputTokens,
			OutputTokens:        usage.OutputTokens,
			TotalTokens:         usage.TotalTokens,
			ReasoningTokens:     usage.ReasoningTokens,
			CacheCreationTokens: usage.CacheCreationTokens,
			CacheReadTokens:     usage.CacheReadTokens,
		})
		step.End(ctx, text.String(), streamErr)
	}, nil
}
