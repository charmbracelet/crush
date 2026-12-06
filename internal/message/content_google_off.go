//go:build nogoogle

package message

import "charm.land/fantasy"

// setGoogleReplayMetadata is a no-op when Google support is excluded at
// build time.
func setGoogleReplayMetadata(*fantasy.ReasoningPart, ReasoningContent) {}
