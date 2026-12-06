//go:build liteprovider && (!nobedrock || !nogoogle)

package anthropic

import (
	"testing"

	"charm.land/fantasy"
	sdkanthropic "charm.land/fantasy/providers/anthropic"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBridgeCacheControlIdentity(t *testing.T) {
	t.Parallel()

	cacheControl := &ProviderCacheControlOptions{
		CacheControl: CacheControl{Type: "ephemeral"},
	}
	sdkCacheControl := sdkanthropic.GetCacheControl(fantasy.ProviderOptions{
		Name: cacheControl,
	})
	require.NotNil(t, sdkCacheControl)
	assert.Equal(t, "ephemeral", sdkCacheControl.CacheType())

	localCacheControl := GetCacheControl(fantasy.ProviderOptions{Name: cacheControl})
	require.NotNil(t, localCacheControl)
	assert.Equal(t, sdkCacheControl, localCacheControl)
}

func TestBridgeReasoningMetadataIdentity(t *testing.T) {
	t.Parallel()

	metadata := &ReasoningOptionMetadata{Signature: "sig", RedactedData: "data"}
	sdkMetadata := sdkanthropic.GetReasoningMetadata(fantasy.ProviderOptions{
		Name: metadata,
	})
	require.NotNil(t, sdkMetadata)
	assert.Equal(t, metadata, sdkMetadata)

	localMetadata := GetReasoningMetadata(fantasy.ProviderOptions{Name: metadata})
	require.NotNil(t, localMetadata)
	assert.Equal(t, sdkMetadata, localMetadata)
}

func TestBridgeHelperParity(t *testing.T) {
	t.Parallel()

	input := map[string]any{
		"thinking": map[string]any{"budget_tokens": 4096},
		"effort":   "low",
	}
	local, err := ParseOptions(input)
	require.NoError(t, err)
	sdk, err := sdkanthropic.ParseOptions(input)
	require.NoError(t, err)
	assert.Equal(t, sdk, local)

	msg := fantasy.Message{
		Role: fantasy.MessageRoleTool,
		Content: []fantasy.MessagePart{
			fantasy.TextPart{Text: "first"},
			fantasy.TextPart{Text: "last"},
		},
		ProviderOptions: fantasy.ProviderOptions{
			Name: &ProviderCacheControlOptions{CacheControl: CacheControl{Type: "ephemeral"}},
		},
	}
	assert.Equal(t, sdkanthropic.ToolResultCacheType(msg, 0), ToolResultCacheType(msg, 0))
	assert.Equal(t, sdkanthropic.ToolResultCacheType(msg, 1), ToolResultCacheType(msg, 1))
}
