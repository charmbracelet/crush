//go:build !nogoogle && !liteprovider

package message

import (
	"charm.land/fantasy"
	"charm.land/fantasy/providers/google"
)

// setGoogleReplayMetadata restores the Google thought signature on a
// reasoning part so it can be replayed to the provider.
func setGoogleReplayMetadata(part *fantasy.ReasoningPart, reasoning ReasoningContent) {
	if reasoning.ThoughtSignature == "" {
		return
	}
	part.ProviderOptions[google.Name] = &google.ReasoningMetadata{
		Signature: reasoning.ThoughtSignature,
		ToolID:    reasoning.ToolID,
	}
}
