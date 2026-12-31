package agent

import (
	"context"
	"errors"
	"strings"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/message"
)

// isContextOverflow reports a provider rejection because the request exceeds
// the model's context window. Fantasy flags the formats it parses; the message
// check covers providers that word it differently, such as MiniMax's
// "context window exceeds limit".
func isContextOverflow(err error) bool {
	var providerErr *fantasy.ProviderError
	if !errors.As(err, &providerErr) {
		return false
	}
	return providerErr.IsContextTooLarge() ||
		strings.Contains(strings.ToLower(providerErr.Message), "context window exceeds")
}

// finishOverflowed ends the message of a step the provider rejected as too
// large, once the session is compacted and about to be retried.
func (a *sessionAgent) finishOverflowed(ctx context.Context, assistant *message.Message) error {
	assistant.FinishThinking()
	assistant.AddFinish(message.FinishReasonEndTurn, "Context too large", "Compacted the session and retrying.")
	writeCtx, cancel := finalWrites(ctx)
	defer cancel()
	return a.messages.Update(writeCtx, *assistant)
}
