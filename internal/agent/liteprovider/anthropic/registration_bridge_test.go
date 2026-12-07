//go:build liteprovider && !nobedrock

package anthropic

import (
	"testing"

	sdkanthropic "charm.land/fantasy/providers/anthropic"
	"github.com/stretchr/testify/assert"
)

// TestRegistrationDecodeTypeBridge proves that in bridge mode each anthropic
// type ID decodes to the SDK type, i.e. the SDK init() registration stands and
// the lite provider does not re-register over it.
func TestRegistrationDecodeTypeBridge(t *testing.T) {
	t.Parallel()

	t.Run("options", func(t *testing.T) {
		_, ok := decodeRegistrationFixture(t, "options").(*sdkanthropic.ProviderOptions)
		assert.True(t, ok)
	})
	t.Run("reasoning_metadata", func(t *testing.T) {
		_, ok := decodeRegistrationFixture(t, "reasoning_metadata").(*sdkanthropic.ReasoningOptionMetadata)
		assert.True(t, ok)
	})
	t.Run("cache_control_options", func(t *testing.T) {
		_, ok := decodeRegistrationFixture(t, "cache_control_options").(*sdkanthropic.ProviderCacheControlOptions)
		assert.True(t, ok)
	})
	t.Run("web_search_result_metadata", func(t *testing.T) {
		_, ok := decodeRegistrationFixture(t, "web_search_result_metadata").(*sdkanthropic.WebSearchResultMetadata)
		assert.True(t, ok)
	})
}
