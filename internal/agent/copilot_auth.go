package agent

import (
	"context"
	"errors"
	"net/http"

	"charm.land/fantasy"
)

// copilotAuthModel marks a Copilot HTTP 403 as an authentication failure.
//
// Copilot's API credential is a short-lived session token minted from the
// long-lived GitHub OAuth token. When GitHub rejects that session token the
// API answers 403 ("forbidden") rather than 401, so fantasy's retry
// middleware would never call OnAuthRefresh and Crush would keep reusing the
// dead token. Marking the error as an auth error lets the existing one-shot
// refresh-and-retry path renew the session token; a 403 that survives the
// refresh is then reported as a credential the user must replace.
type copilotAuthModel struct {
	fantasy.LanguageModel
}

// newCopilotAuthModel wraps m so Copilot 403 errors are marked as auth
// failures. A nil model stays nil.
func newCopilotAuthModel(m fantasy.LanguageModel) fantasy.LanguageModel {
	if m == nil {
		return nil
	}
	return copilotAuthModel{LanguageModel: m}
}

// Generate implements [fantasy.LanguageModel].
func (m copilotAuthModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	resp, err := m.LanguageModel.Generate(ctx, call)
	return resp, markCopilotForbidden(err)
}

// Stream implements [fantasy.LanguageModel]. Providers report an HTTP error
// either from Stream itself or as an error part once the stream is consumed,
// so both have to be marked.
func (m copilotAuthModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	stream, err := m.LanguageModel.Stream(ctx, call)
	if err != nil {
		return nil, markCopilotForbidden(err)
	}
	return func(yield func(fantasy.StreamPart) bool) {
		stream(func(part fantasy.StreamPart) bool {
			if part.Type == fantasy.StreamPartTypeError {
				part.Error = markCopilotForbidden(part.Error)
			}
			return yield(part)
		})
	}, nil
}

// markCopilotForbidden returns err with AuthError set when it is a Copilot
// 403 ProviderError. Other errors pass through unchanged.
func markCopilotForbidden(err error) error {
	var providerErr *fantasy.ProviderError
	if err == nil || !errors.As(err, &providerErr) {
		return err
	}
	if providerErr.StatusCode != http.StatusForbidden || providerErr.AuthError {
		return err
	}
	marked := *providerErr
	marked.AuthError = true
	return &marked
}
