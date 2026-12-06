//go:build liteprovider

package openai

import (
	"encoding/json"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProviderTypeIDs(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "openai.options", TypeProviderOptions)
	assert.Equal(t, "openai.file_options", TypeProviderFileOptions)
	assert.Equal(t, "openai.metadata", TypeProviderMetadata)
	assert.Equal(t, "openai.responses.options", TypeResponsesProviderOptions)
	assert.Equal(t, "openai.responses.metadata", TypeResponsesProviderMetadata)
	assert.Equal(t, "openai.responses.reasoning_metadata", TypeResponsesReasoningMetadata)
	assert.Equal(t, "openai.responses.web_search_call_metadata", TypeWebSearchCallMetadata)

	assert.Equal(t, IncludeType("reasoning.encrypted_content"), IncludeReasoningEncryptedContent)
}

func TestProviderTypeRegistryRoundTrip(t *testing.T) {
	t.Parallel()

	encrypted := "enc"
	cases := []struct {
		name   string
		typeID string
		value  fantasy.ProviderOptionsData
	}{
		{
			name:   "provider options",
			typeID: TypeProviderOptions,
			value: &ProviderOptions{
				User:            ptr("user-1"),
				ReasoningEffort: ReasoningEffortOption(ReasoningEffortHigh),
				Store:           ptr(false),
			},
		},
		{
			name:   "file options",
			typeID: TypeProviderFileOptions,
			value:  &ProviderFileOptions{ImageDetail: "high"},
		},
		{
			name:   "metadata",
			typeID: TypeProviderMetadata,
			value: &ProviderMetadata{
				Logprobs: []TokenLogprob{{Token: "a", Logprob: -0.5}},
				ExtraFields: map[string]json.RawMessage{
					"custom": json.RawMessage(`true`),
				},
			},
		},
		{
			name:   "responses options",
			typeID: TypeResponsesProviderOptions,
			value: &ResponsesProviderOptions{
				Include:          []IncludeType{IncludeReasoningEncryptedContent},
				ReasoningSummary: ptr("auto"),
				Store:            ptr(true),
			},
		},
		{
			name:   "responses metadata",
			typeID: TypeResponsesProviderMetadata,
			value:  &ResponsesProviderMetadata{ResponseID: "resp_1"},
		},
		{
			name:   "responses reasoning metadata",
			typeID: TypeResponsesReasoningMetadata,
			value: &ResponsesReasoningMetadata{
				ItemID:           "rs_1",
				EncryptedContent: &encrypted,
				Summary:          []string{"Think"},
			},
		},
		{
			name:   "web search call metadata",
			typeID: TypeWebSearchCallMetadata,
			value: &WebSearchCallMetadata{
				ItemID: "ws_1",
				Action: &WebSearchAction{Type: "search", Query: "weather"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			raw, err := json.Marshal(tc.value)
			require.NoError(t, err)
			assert.Contains(t, string(raw), `"type":"`+tc.typeID+`"`)

			decoded, err := fantasy.UnmarshalProviderOptions(map[string]json.RawMessage{Name: raw})
			require.NoError(t, err)
			require.Contains(t, decoded, Name)
			assert.IsType(t, tc.value, decoded[Name])
		})
	}
}

func TestParseOptions(t *testing.T) {
	t.Parallel()

	options, err := ParseOptions(map[string]any{
		"logit_bias":          map[string]any{"42": int64(5)},
		"reasoning_effort":    "high",
		"store":               false,
		"parallel_tool_calls": true,
	})
	require.NoError(t, err)
	require.NotNil(t, options.LogitBias)
	assert.Equal(t, int64(5), options.LogitBias["42"])
	require.NotNil(t, options.ReasoningEffort)
	assert.Equal(t, ReasoningEffortHigh, *options.ReasoningEffort)
	require.NotNil(t, options.Store)
	assert.False(t, *options.Store)
	require.NotNil(t, options.ParallelToolCalls)
	assert.True(t, *options.ParallelToolCalls)
}

func TestParseResponsesOptions(t *testing.T) {
	t.Parallel()

	options, err := ParseResponsesOptions(map[string]any{
		"include":           []any{"reasoning.encrypted_content"},
		"reasoning_summary": "auto",
		"store":             true,
	})
	require.NoError(t, err)
	assert.Equal(t, []IncludeType{IncludeReasoningEncryptedContent}, options.Include)
	require.NotNil(t, options.ReasoningSummary)
	assert.Equal(t, "auto", *options.ReasoningSummary)
	require.NotNil(t, options.Store)
	assert.True(t, *options.Store)
}

func TestIsResponsesModel(t *testing.T) {
	t.Parallel()

	assert.True(t, IsResponsesModel("gpt-4o"))
	assert.True(t, IsResponsesModel("gpt-4.1-mini"))
	assert.True(t, IsResponsesModel("gpt-5"))
	assert.True(t, IsResponsesModel("gpt-5.4-mini"))
	assert.True(t, IsResponsesModel("gpt-10"))
	assert.False(t, IsResponsesModel("some-local-model"))

	assert.True(t, IsResponsesReasoningModel("gpt-5"))
	assert.True(t, IsResponsesReasoningModel("o3"))
	assert.False(t, IsResponsesReasoningModel("gpt-4o"))
	assert.False(t, IsResponsesReasoningModel("some-local-model"))
}

func TestGetReasoningMetadata(t *testing.T) {
	t.Parallel()

	metadata := &ResponsesReasoningMetadata{ItemID: "rs_1"}
	got := GetReasoningMetadata(fantasy.ProviderOptions{Name: metadata})
	assert.Same(t, metadata, got)

	assert.Nil(t, GetReasoningMetadata(fantasy.ProviderOptions{Name: &ProviderOptions{}}))
	assert.Nil(t, GetReasoningMetadata(fantasy.ProviderOptions{}))
}
