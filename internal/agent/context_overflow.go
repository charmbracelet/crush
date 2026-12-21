package agent

import (
	"errors"
	"strings"

	"charm.land/fantasy"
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
