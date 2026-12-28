package agent

import (
	"context"

	"charm.land/fantasy"
)

// attemptErrorModel records why a request failed. Fantasy's OnRetry only
// carries provider errors, so a dropped connection reaches it as nil.
type attemptErrorModel struct {
	fantasy.LanguageModel
	err *error
}

func (m attemptErrorModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	*m.err = nil
	stream, err := m.LanguageModel.Stream(ctx, call)
	if err != nil {
		*m.err = err
		return nil, err
	}
	return func(yield func(fantasy.StreamPart) bool) {
		for part := range stream {
			if part.Type == fantasy.StreamPartTypeError {
				*m.err = part.Error
			}
			if !yield(part) {
				return
			}
		}
	}, nil
}
