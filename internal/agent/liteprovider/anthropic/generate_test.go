//go:build liteprovider

package anthropic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerateParsesResponse(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("testdata", "generate.json"))
	require.NoError(t, err)

	handler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}
	model := newTestLanguageModel(t, handler)

	response, err := model.Generate(context.Background(), fantasy.Call{
		Prompt: fantasy.Prompt{fantasy.NewUserMessage("hi")},
	})
	require.NoError(t, err)

	require.Len(t, response.Content, 3)
	reasoning, ok := fantasy.AsContentType[fantasy.ReasoningContent](response.Content[0])
	require.True(t, ok)
	assert.Equal(t, "reasoning", reasoning.Text)
	assert.Equal(t, "sig-gen", reasoning.ProviderMetadata[Name].(*ReasoningOptionMetadata).Signature)

	text, ok := fantasy.AsContentType[fantasy.TextContent](response.Content[1])
	require.True(t, ok)
	assert.Equal(t, "Hello", text.Text)

	toolCall, ok := fantasy.AsContentType[fantasy.ToolCallContent](response.Content[2])
	require.True(t, ok)
	assert.Equal(t, "toolu_gen", toolCall.ToolCallID)
	assert.Equal(t, "lookup", toolCall.ToolName)
	assert.JSONEq(t, `{"q":"x"}`, toolCall.Input)

	assert.Equal(t, fantasy.FinishReasonToolCalls, response.FinishReason)
	assert.Equal(t, int64(30), response.Usage.InputTokens)
	assert.Equal(t, int64(12), response.Usage.OutputTokens)
	assert.Equal(t, int64(2), response.Usage.CacheCreationTokens)
	assert.Equal(t, int64(3), response.Usage.CacheReadTokens)
	assert.Equal(t, int64(47), response.Usage.TotalTokens)
}

func TestGenerateRequestBuild(t *testing.T) {
	t.Parallel()

	var captured map[string]any
	handler := func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "test-key", r.Header.Get("x-api-key"))
		assert.Equal(t, anthropicVersion, r.Header.Get("anthropic-version"))
		assert.Equal(t, "custom-value", r.Header.Get("X-Custom"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&captured))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_req","content":[],"stop_reason":"end_turn","usage":{}}`))
	}

	server := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(server.Close)
	provider, err := New(
		WithAPIKey("test-key"),
		WithBaseURL(server.URL),
		WithHeaders(map[string]string{"X-Custom": "custom-value"}),
	)
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "claude-test")
	require.NoError(t, err)

	cacheOptions := NewProviderCacheControlOptions(&ProviderCacheControlOptions{
		CacheControl: CacheControl{Type: "ephemeral"},
	})
	temperature := 0.5
	call := fantasy.Call{
		Prompt: fantasy.Prompt{
			{
				Role: fantasy.MessageRoleSystem,
				Content: []fantasy.MessagePart{
					fantasy.TextPart{Text: "be nice", ProviderOptions: cacheOptions},
				},
			},
			fantasy.NewUserMessage("hello"),
			{
				Role: fantasy.MessageRoleAssistant,
				Content: []fantasy.MessagePart{
					fantasy.ReasoningPart{
						Text:            "thinking",
						ProviderOptions: fantasy.ProviderOptions{Name: &ReasoningOptionMetadata{Signature: "sig"}},
					},
					fantasy.TextPart{Text: "answer"},
					fantasy.ToolCallPart{
						ToolCallID: "toolu_req",
						ToolName:   "fn",
						Input:      `{"a":1}`,
					},
				},
			},
			{
				Role: fantasy.MessageRoleTool,
				Content: []fantasy.MessagePart{
					fantasy.ToolResultPart{
						ToolCallID: "toolu_req",
						Output:     fantasy.ToolResultOutputContentText{Text: "result"},
					},
				},
			},
		},
		Tools: []fantasy.Tool{
			fantasy.FunctionTool{
				Name:        "fn",
				Description: "does things",
				InputSchema: map[string]any{
					"properties": map[string]any{
						"a": map[string]any{"type": "number"},
					},
					"required": []string{"a"},
				},
				ProviderOptions: cacheOptions,
			},
		},
		Temperature: &temperature,
		ProviderOptions: NewProviderOptions(&ProviderOptions{
			Thinking:  &ThinkingProviderOption{BudgetTokens: 2048},
			ExtraBody: map[string]any{"custom": "x"},
		}),
	}

	_, err = model.Generate(context.Background(), call)
	require.NoError(t, err)
	require.NotNil(t, captured)

	assert.Equal(t, "claude-test", captured["model"])
	assert.Equal(t, float64(4096), captured["max_tokens"])
	assert.Equal(t, "x", captured["custom"])
	_, hasTemperature := captured["temperature"]
	assert.False(t, hasTemperature, "temperature is dropped when thinking is enabled")

	system := asSlice(t, captured["system"])
	require.Len(t, system, 1)
	systemBlock := asMap(t, system[0])
	assert.Equal(t, "be nice", systemBlock["text"])
	assert.Equal(t, "ephemeral", asMap(t, systemBlock["cache_control"])["type"])

	thinking := asMap(t, captured["thinking"])
	assert.Equal(t, "enabled", thinking["type"])
	assert.Equal(t, float64(2048), thinking["budget_tokens"])

	tools := asSlice(t, captured["tools"])
	require.Len(t, tools, 1)
	tool := asMap(t, tools[0])
	assert.Equal(t, "fn", tool["name"])
	assert.Equal(t, "does things", tool["description"])
	schema := asMap(t, tool["input_schema"])
	assert.Equal(t, "object", schema["type"])
	assert.Equal(t, []any{"a"}, schema["required"])
	assert.Equal(t, "ephemeral", asMap(t, tool["cache_control"])["type"])

	messages := asSlice(t, captured["messages"])
	require.Len(t, messages, 3)

	user := asMap(t, messages[0])
	assert.Equal(t, "user", user["role"])
	assert.Equal(t, "hello", asMap(t, asSlice(t, user["content"])[0])["text"])

	assistant := asMap(t, messages[1])
	assert.Equal(t, "assistant", assistant["role"])
	assistantContent := asSlice(t, assistant["content"])
	thinkingBlock := findBlock(t, assistantContent, "thinking")
	require.NotNil(t, thinkingBlock)
	assert.Equal(t, "thinking", thinkingBlock["thinking"])
	assert.Equal(t, "sig", thinkingBlock["signature"])
	assert.Equal(t, "answer", findBlock(t, assistantContent, "text")["text"])
	toolUse := findBlock(t, assistantContent, "tool_use")
	require.NotNil(t, toolUse)
	assert.Equal(t, "toolu_req", toolUse["id"])
	assert.Equal(t, float64(1), asMap(t, toolUse["input"])["a"])

	toolMessage := asMap(t, messages[2])
	assert.Equal(t, "user", toolMessage["role"])
	toolResult := findBlock(t, asSlice(t, toolMessage["content"]), "tool_result")
	require.NotNil(t, toolResult)
	assert.Equal(t, "toolu_req", toolResult["tool_use_id"])
	assert.Equal(t, "result", asMap(t, asSlice(t, toolResult["content"])[0])["text"])
}

func asMap(t *testing.T, value any) map[string]any {
	t.Helper()
	m, ok := value.(map[string]any)
	require.True(t, ok, "expected map, got %T", value)
	return m
}

func asSlice(t *testing.T, value any) []any {
	t.Helper()
	s, ok := value.([]any)
	require.True(t, ok, "expected slice, got %T", value)
	return s
}

func findBlock(t *testing.T, blocks []any, blockType string) map[string]any {
	t.Helper()
	for _, raw := range blocks {
		block := asMap(t, raw)
		if block["type"] == blockType {
			return block
		}
	}
	return nil
}
