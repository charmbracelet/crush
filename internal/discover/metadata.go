package discover

import (
	"slices"

	"charm.land/catwalk/v3/pkg/catwalk"
)

// discoveredModel mirrors one entry of a provider's /v1/models response.
// Endpoints spell capabilities and limits differently, so every common
// spelling is decoded and consulted in order of specificity. Only the fields
// Crush registers models from are modeled; the rest of the payload is
// discarded by the decoder.
type discoveredModel struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	DisplayName     string   `json:"display_name"`
	ContextWindow   int64    `json:"context_window"`
	ContextLength   int64    `json:"context_length"`
	MaxContextLen   int64    `json:"max_context_length"`
	MaxContextToken int64    `json:"max_context_tokens"`
	InputModalities []string `json:"input_modalities"`
	Modalities      struct {
		Input []string `json:"input"`
	} `json:"modalities"`
	// Metadata nests the same fields under "metadata", where several
	// gateways publish them instead of at the top level.
	Metadata *discoveredModel `json:"metadata"`

	// Vision is read from an explicit "vision" capability flag, which
	// endpoints that do not report modalities use. When set it takes
	// precedence over the modality list.
	Vision *bool `json:"vision"`
}

// applyDiscoveredMetadata fills the zero-valued fields of m from what the
// provider's /v1/models entry reported. Only absent fields are written, so a
// value the user set in crush.json or crushrc always wins; models the user
// listed by ID are skipped by DiscoverModels altogether.
//
// Capability inference cannot distinguish "the endpoint says no" from "the
// endpoint says nothing": a model that reports no image modality keeps
// Vision false either way, and only a positive signal flips it. A provider
// that wants to override in the other direction sets DefaultCapabilities.
func applyDiscoveredMetadata(m *catwalk.Model, entry discoveredModel) {
	if ctx := entry.contextWindow(); ctx > 0 && m.ContextWindow == 0 {
		m.ContextWindow = ctx
	}

	if name := entry.name(); name != "" && m.Name == m.ID {
		m.Name = name
	}

	if entry.visionFlag() != nil {
		m.Capabilities.Vision = *entry.visionFlag()
		return
	}

	if modalities := entry.modalities(); len(modalities) > 0 {
		if slices.Contains(modalities, "image") {
			m.Capabilities.Vision = true
		}
		if slices.Contains(modalities, "audio") {
			m.Capabilities.Audio = true
		}
	}
}

// visionFlag returns an explicit vision capability flag, preferring a
// top-level value over one nested under "metadata".
func (e discoveredModel) visionFlag() *bool {
	if e.Vision != nil {
		return e.Vision
	}
	if e.Metadata != nil {
		return e.Metadata.visionFlag()
	}
	return nil
}

// applyDefaultCapabilities forces the capabilities a provider was
// configured to override. A nil capability leaves the value discovery
// found in place.
func applyDefaultCapabilities(m *catwalk.Model, vision, audio *bool) {
	if vision != nil {
		m.Capabilities.Vision = *vision
	}
	if audio != nil {
		m.Capabilities.Audio = *audio
	}
}

// contextWindow returns the entry's context window, preferring a top-level
// value over one nested under "metadata".
func (e discoveredModel) contextWindow() int64 {
	for _, v := range []int64{e.ContextWindow, e.ContextLength, e.MaxContextLen, e.MaxContextToken} {
		if v > 0 {
			return v
		}
	}
	if e.Metadata != nil {
		return e.Metadata.contextWindow()
	}
	return 0
}

// name returns the entry's display name, if it reports one that is not
// simply its ID.
func (e discoveredModel) name() string {
	if e.Name != "" {
		return e.Name
	}
	if e.DisplayName != "" {
		return e.DisplayName
	}
	if e.Metadata != nil {
		return e.Metadata.name()
	}
	return ""
}

// modalities returns the modalities the model accepts, consulting the
// nested "metadata" object when the entry does not list them at the top
// level.
func (e discoveredModel) modalities() []string {
	if len(e.InputModalities) > 0 {
		return e.InputModalities
	}
	if len(e.Modalities.Input) > 0 {
		return e.Modalities.Input
	}
	if e.Metadata != nil {
		return e.Metadata.modalities()
	}
	return nil
}
