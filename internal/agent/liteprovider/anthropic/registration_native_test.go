//go:build liteprovider && nobedrock

package anthropic

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestRegistrationDecodeTypeNative proves that in pure mode each anthropic
// type ID decodes to the lite type, i.e. the lite init() registration ran.
func TestRegistrationDecodeTypeNative(t *testing.T) {
	t.Parallel()

	t.Run("options", func(t *testing.T) {
		_, ok := decodeRegistrationFixture(t, "options").(*ProviderOptions)
		assert.True(t, ok)
	})
	t.Run("reasoning_metadata", func(t *testing.T) {
		_, ok := decodeRegistrationFixture(t, "reasoning_metadata").(*ReasoningOptionMetadata)
		assert.True(t, ok)
	})
	t.Run("cache_control_options", func(t *testing.T) {
		_, ok := decodeRegistrationFixture(t, "cache_control_options").(*ProviderCacheControlOptions)
		assert.True(t, ok)
	})
	t.Run("web_search_result_metadata", func(t *testing.T) {
		_, ok := decodeRegistrationFixture(t, "web_search_result_metadata").(*WebSearchResultMetadata)
		assert.True(t, ok)
	})
}
