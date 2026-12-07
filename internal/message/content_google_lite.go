//go:build liteprovider && !nogoogle

package message

import (
	"charm.land/fantasy"
	lpgoogle "github.com/charmbracelet/crush/internal/agent/liteprovider/google"
)

// setGoogleReplayMetadata restores the Google thought signature on a
// reasoning part so it can be replayed to the provider.
func setGoogleReplayMetadata(part *fantasy.ReasoningPart, reasoning ReasoningContent) {
	if reasoning.ThoughtSignature == "" {
		return
	}
	part.ProviderOptions[lpgoogle.Name] = &lpgoogle.ReasoningMetadata{
		Signature: reasoning.ThoughtSignature,
		ToolID:    reasoning.ToolID,
	}
}
