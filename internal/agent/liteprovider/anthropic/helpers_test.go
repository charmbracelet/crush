//go:build liteprovider

package anthropic

import (
	"encoding/json"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseOptionsRoundTrip(t *testing.T) {
	t.Parallel()

	options, err := ParseOptions(map[string]any{
		"thinking":                  map[string]any{"budget_tokens": 2048},
		"effort":                    "high",
		"send_reasoning":            false,
		"disable_parallel_tool_use": true,
	})
	require.NoError(t, err)
	require.NotNil(t, options.Thinking)
	assert.Equal(t, int64(2048), options.Thinking.BudgetTokens)
	require.NotNil(t, options.Effort)
	assert.Equal(t, EffortHigh, *options.Effort)
	require.NotNil(t, options.SendReasoning)
	assert.False(t, *options.SendReasoning)
	require.NotNil(t, options.DisableParallelToolUse)
	assert.True(t, *options.DisableParallelToolUse)
}

func TestParseOptionsMalformed(t *testing.T) {
	t.Parallel()

	_, err := ParseOptions(map[string]any{"thinking": "not-a-map"})
	require.Error(t, err)
}

func TestGetCacheControl(t *testing.T) {
	t.Parallel()

	cc := &ProviderCacheControlOptions{CacheControl: CacheControl{Type: "ephemeral"}}
	got := GetCacheControl(fantasy.ProviderOptions{Name: cc})
	require.NotNil(t, got)
	assert.Equal(t, "ephemeral", got.CacheType())

	assert.Nil(t, GetCacheControl(fantasy.ProviderOptions{
		Name: &ReasoningOptionMetadata{Signature: "sig"},
	}))
	assert.Nil(t, GetCacheControl(fantasy.ProviderOptions{}))
}

func TestGetReasoningMetadata(t *testing.T) {
	t.Parallel()

	metadata := &ReasoningOptionMetadata{Signature: "sig", RedactedData: "redacted"}
	got := GetReasoningMetadata(fantasy.ProviderOptions{Name: metadata})
	require.NotNil(t, got)
	assert.Equal(t, "sig", got.Signature)
	assert.Equal(t, "redacted", got.RedactedData)

	assert.Nil(t, GetReasoningMetadata(fantasy.ProviderOptions{
		Name: &ProviderCacheControlOptions{CacheControl: CacheControl{Type: "ephemeral"}},
	}))
	assert.Nil(t, GetReasoningMetadata(fantasy.ProviderOptions{}))
}

func TestToolResultCacheType(t *testing.T) {
	t.Parallel()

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

	assert.Equal(t, "", ToolResultCacheType(msg, 0))
	assert.Equal(t, "ephemeral", ToolResultCacheType(msg, 1))
	assert.Equal(t, "", ToolResultCacheType(msg, -1))
	assert.Equal(t, "", ToolResultCacheType(msg, 2))

	partOverride := msg
	partOverride.Content = []fantasy.MessagePart{
		fantasy.TextPart{
			Text: "first",
			ProviderOptions: fantasy.ProviderOptions{
				Name: &ProviderCacheControlOptions{CacheControl: CacheControl{Type: "1h"}},
			},
		},
		fantasy.TextPart{Text: "last"},
	}
	assert.Equal(t, "1h", ToolResultCacheType(partOverride, 0))
	assert.Equal(t, "ephemeral", ToolResultCacheType(partOverride, 1))
}

func TestNewProviderOptions(t *testing.T) {
	t.Parallel()

	options := &ProviderOptions{Thinking: &ThinkingProviderOption{BudgetTokens: 1024}}
	providerOptions := NewProviderOptions(options)
	require.Contains(t, providerOptions, Name)
	assert.Same(t, options, providerOptions[Name])

	cacheControl := &ProviderCacheControlOptions{CacheControl: CacheControl{Type: "ephemeral"}}
	cacheOptions := NewProviderCacheControlOptions(cacheControl)
	require.Contains(t, cacheOptions, Name)
	assert.Same(t, cacheControl, cacheOptions[Name])
}

func TestProviderTypeRoundTrip(t *testing.T) {
	t.Parallel()

	options := &ProviderOptions{
		Thinking:  &ThinkingProviderOption{BudgetTokens: 1024},
		ExtraBody: map[string]any{"foo": "bar"},
	}
	raw, err := json.Marshal(options)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"type":"`+TypeProviderOptions+`"`)

	decoded, err := fantasy.UnmarshalProviderOptions(map[string]json.RawMessage{Name: raw})
	require.NoError(t, err)
	require.Contains(t, decoded, Name)
	roundTripped, ok := decoded[Name].(*ProviderOptions)
	require.True(t, ok)
	require.NotNil(t, roundTripped.Thinking)
	assert.Equal(t, int64(1024), roundTripped.Thinking.BudgetTokens)
	assert.Equal(t, "bar", roundTripped.ExtraBody["foo"])

	reasoning := &ReasoningOptionMetadata{Signature: "sig"}
	raw, err = json.Marshal(reasoning)
	require.NoError(t, err)
	decodedMeta, err := fantasy.UnmarshalProviderMetadata(map[string]json.RawMessage{Name: raw})
	require.NoError(t, err)
	meta, ok := decodedMeta[Name].(*ReasoningOptionMetadata)
	require.True(t, ok)
	assert.Equal(t, "sig", meta.Signature)

	cache := &ProviderCacheControlOptions{CacheControl: CacheControl{Type: "ephemeral"}}
	raw, err = json.Marshal(cache)
	require.NoError(t, err)
	decodedCache, err := fantasy.UnmarshalProviderOptions(map[string]json.RawMessage{Name: raw})
	require.NoError(t, err)
	cacheOut, ok := decodedCache[Name].(*ProviderCacheControlOptions)
	require.True(t, ok)
	assert.Equal(t, "ephemeral", cacheOut.CacheControl.Type)
}
