//go:build liteprovider && (!nobedrock || !nogoogle)

package anthropic

import sdkanthropic "charm.land/fantasy/providers/anthropic"

// The SDK anthropic package is still linked in bridge mode (via bedrock or
// google), so bind the lite names to the SDK identities. This keeps runtime
// type assertions in the SDK code working against values Crush produces.
type (
	ProviderOptions             = sdkanthropic.ProviderOptions
	ThinkingProviderOption      = sdkanthropic.ThinkingProviderOption
	Effort                      = sdkanthropic.Effort
	ThinkingDisplay             = sdkanthropic.ThinkingDisplay
	ReasoningOptionMetadata     = sdkanthropic.ReasoningOptionMetadata
	ProviderCacheControlOptions = sdkanthropic.ProviderCacheControlOptions
	CacheControl                = sdkanthropic.CacheControl
	WebSearchResultMetadata     = sdkanthropic.WebSearchResultMetadata
	WebSearchResultItem         = sdkanthropic.WebSearchResultItem
)

const (
	Name = sdkanthropic.Name

	DefaultURL = sdkanthropic.DefaultURL

	TypeProviderOptions         = sdkanthropic.TypeProviderOptions
	TypeReasoningOptionMetadata = sdkanthropic.TypeReasoningOptionMetadata
	TypeProviderCacheControl    = sdkanthropic.TypeProviderCacheControl
	TypeWebSearchResultMetadata = sdkanthropic.TypeWebSearchResultMetadata

	EffortLow    = sdkanthropic.EffortLow
	EffortMedium = sdkanthropic.EffortMedium
	EffortHigh   = sdkanthropic.EffortHigh
	EffortXHigh  = sdkanthropic.EffortXHigh
	EffortMax    = sdkanthropic.EffortMax

	ThinkingDisplaySummarized = sdkanthropic.ThinkingDisplaySummarized
	ThinkingDisplayOmitted    = sdkanthropic.ThinkingDisplayOmitted
)

// Compile-time guards: every aliased type must keep the SDK identity.
var (
	_ *ProviderOptions             = (*sdkanthropic.ProviderOptions)(nil)
	_ *ThinkingProviderOption      = (*sdkanthropic.ThinkingProviderOption)(nil)
	_ *Effort                      = (*sdkanthropic.Effort)(nil)
	_ *ThinkingDisplay             = (*sdkanthropic.ThinkingDisplay)(nil)
	_ *ReasoningOptionMetadata     = (*sdkanthropic.ReasoningOptionMetadata)(nil)
	_ *ProviderCacheControlOptions = (*sdkanthropic.ProviderCacheControlOptions)(nil)
	_ *CacheControl                = (*sdkanthropic.CacheControl)(nil)
	_ *WebSearchResultMetadata     = (*sdkanthropic.WebSearchResultMetadata)(nil)
	_ *WebSearchResultItem         = (*sdkanthropic.WebSearchResultItem)(nil)
)
