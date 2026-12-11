package agent

import (
	"context"
	"sync"

	"charm.land/fantasy"
)

type noToolsKey struct{}

// WithNoTools marks one prompt as a text-only turn, without changing the
// coordinator or the configuration shared with other turns.
func WithNoTools(ctx context.Context) context.Context {
	return withNoTools(ctx, true)
}

func withNoTools(ctx context.Context, noTools bool) context.Context {
	if NoTools(ctx) == noTools {
		return ctx
	}
	return context.WithValue(ctx, noToolsKey{}, noTools)
}

// NoTools reports whether the caller requested a turn without tools.
func NoTools(ctx context.Context) bool {
	return ctx.Value(noToolsKey{}) == true
}

const noToolsPrompt = "You are Crush, a helpful assistant. Answer the user's request directly using the information available in the conversation. You do not have tools or access to the workspace or the web in this turn. Be clear when you cannot verify something or take an action."

// textOnlyModel drops tool events before Fantasy can validate, repair,
// execute or add them to the conversation. Providers need not honor the
// absence of tools when deciding what to emit.
type textOnlyModel struct{ fantasy.LanguageModel }

func (m textOnlyModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	call.Tools = nil
	// Providers differ on whether tool_choice is valid without a tool list.
	call.ToolChoice = nil
	stream, err := m.LanguageModel.Stream(WithNoTools(ctx), call)
	if err != nil {
		return nil, err
	}
	return func(yield func(fantasy.StreamPart) bool) {
		for part := range stream {
			switch part.Type {
			case fantasy.StreamPartTypeToolInputStart, fantasy.StreamPartTypeToolInputDelta,
				fantasy.StreamPartTypeToolInputEnd, fantasy.StreamPartTypeToolCall, fantasy.StreamPartTypeToolResult:
				continue
			case fantasy.StreamPartTypeFinish:
				if part.FinishReason == fantasy.FinishReasonToolCalls {
					part.FinishReason = fantasy.FinishReasonStop
				}
			}
			if !yield(part) {
				return
			}
		}
	}, nil
}

// Providers with verbatim extra request fields need a separate SDK client:
// those fields can enable server-side tools even when Call.Tools is empty.
// Build the extra-free model lazily and reuse it for tool-free requests.
type providerWithExtraBody struct {
	fantasy.Provider
	withoutExtraBody func() (fantasy.Provider, error)
}

func (p providerWithExtraBody) LanguageModel(ctx context.Context, id string) (fantasy.LanguageModel, error) {
	model, err := p.Provider.LanguageModel(ctx, id)
	if err != nil {
		return nil, err
	}
	return modelWithExtraBody{
		LanguageModel: model,
		withoutExtraBody: sync.OnceValues(func() (fantasy.LanguageModel, error) {
			provider, err := p.withoutExtraBody()
			if err != nil {
				return nil, err
			}
			return provider.LanguageModel(context.Background(), id)
		}),
	}, nil
}

type modelWithExtraBody struct {
	fantasy.LanguageModel
	withoutExtraBody func() (fantasy.LanguageModel, error)
}

func (m modelWithExtraBody) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	model := m.LanguageModel
	if NoTools(ctx) {
		var err error
		model, err = m.withoutExtraBody()
		if err != nil {
			return nil, err
		}
	}
	return model.Stream(ctx, call)
}
