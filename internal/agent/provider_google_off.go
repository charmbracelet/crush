//go:build nogoogle

package agent

import (
	"errors"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/message"
)

// googleProviderName is kept for routing and string comparisons even when
// Google support is excluded at build time.
const googleProviderName = "google"

func (c *coordinator) buildGoogleProvider(string, string, map[string]string) (fantasy.Provider, error) {
	return nil, errors.New("gemini provider disabled at build time (rebuild without -tags nogoogle)")
}

func (c *coordinator) buildGoogleVertexProvider(map[string]string, map[string]string) (fantasy.Provider, error) {
	return nil, errors.New("vertex provider disabled at build time (rebuild without -tags nogoogle)")
}

func applyGoogleOptions(map[string]any, fantasy.ProviderOptions, Model, string) {}

func appendGoogleReasoningMetadata(*message.Message, fantasy.ReasoningContent) {}
