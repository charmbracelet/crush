//go:build liteprovider && !nogoogle

package google

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

func testCall(prompt fantasy.Prompt) fantasy.Call {
	return fantasy.Call{Prompt: prompt}
}

func userPrompt(text string) fantasy.Prompt {
	return fantasy.Prompt{{
		Role:    fantasy.MessageRoleUser,
		Content: []fantasy.MessagePart{fantasy.TextPart{Text: text}},
	}}
}

func TestGenerateGemini(t *testing.T) {
	t.Parallel()

	var (
		gotPath   string
		gotAPIKey string
		gotBody   generateContentRequest
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAPIKey = r.Header.Get("x-goog-api-key")
		require.NoError(t, json.NewDecoder(r.Body).Decode(&gotBody))
		_, _ = io.WriteString(w, `{
			"candidates": [{
				"content": {"parts": [
					{"text": "thinking", "thought": true, "thoughtSignature": "c2ln"},
					{"text": "hello", "thoughtSignature": "c2ln"},
					{"functionCall": {"id": "call-1", "name": "do", "args": {"x": 1}}}
				]},
				"finishReason": "STOP"
			}],
			"usageMetadata": {
				"promptTokenCount": 10,
				"candidatesTokenCount": 5,
				"thoughtsTokenCount": 3,
				"totalTokenCount": 15
			}
		}`)
	}))
	defer server.Close()

	provider, err := New(
		WithBaseURL(server.URL),
		WithGeminiAPIKey("test-key"),
	)
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "gemini-test")
	require.NoError(t, err)

	prompt := fantasy.Prompt{
		{Role: fantasy.MessageRoleSystem, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "be nice"}}},
		{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}}},
	}
	temp := 0.5
	call := testCall(prompt)
	call.Temperature = &temp

	resp, err := model.Generate(context.Background(), call)
	require.NoError(t, err)

	require.Equal(t, "/v1beta/models/gemini-test:generateContent", gotPath)
	require.Equal(t, "test-key", gotAPIKey)
	require.NotNil(t, gotBody.SystemInstruction)
	require.Equal(t, "be nice", gotBody.SystemInstruction.Parts[0].Text)
	require.Len(t, gotBody.Contents, 1)
	require.Equal(t, "user", gotBody.Contents[0].Role)
	require.NotNil(t, gotBody.GenerationConfig.Temperature)
	require.InDelta(t, 0.5, *gotBody.GenerationConfig.Temperature, 0.0001)

	require.Equal(t, fantasy.FinishReasonToolCalls, resp.FinishReason)
	require.Len(t, resp.Content, 4)

	reasoning, ok := fantasy.AsContentType[fantasy.ReasoningContent](resp.Content[0])
	require.True(t, ok)
	require.Equal(t, "thinking", reasoning.Text)
	require.Equal(t, "sig", reasoning.ProviderMetadata[Name].(*ReasoningMetadata).Signature)

	// The text part repeats the signature, but the previous reasoning already
	// carries one, so the mapper appends a signature-only reasoning part.
	signatureOnly, ok := fantasy.AsContentType[fantasy.ReasoningContent](resp.Content[1])
	require.True(t, ok)
	require.Empty(t, signatureOnly.Text)
	require.Equal(t, "sig", signatureOnly.ProviderMetadata[Name].(*ReasoningMetadata).Signature)

	text, ok := fantasy.AsContentType[fantasy.TextContent](resp.Content[2])
	require.True(t, ok)
	require.Equal(t, "hello", text.Text)

	toolCall, ok := fantasy.AsContentType[fantasy.ToolCallContent](resp.Content[3])
	require.True(t, ok)
	require.Equal(t, "call-1", toolCall.ToolCallID)
	require.Equal(t, "do", toolCall.ToolName)
	require.JSONEq(t, `{"x":1}`, toolCall.Input)

	// Gemini reports thoughts folded into candidates (prompt + candidates ==
	// total), so output stays as-is.
	require.Equal(t, int64(10), resp.Usage.InputTokens)
	require.Equal(t, int64(5), resp.Usage.OutputTokens)
	require.Equal(t, int64(3), resp.Usage.ReasoningTokens)
	require.Equal(t, int64(15), resp.Usage.TotalTokens)
}

func TestGenerateVertexRequest(t *testing.T) {
	t.Parallel()

	var (
		gotPath string
		gotAuth string
		gotBody generateContentRequest
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		require.NoError(t, json.NewDecoder(r.Body).Decode(&gotBody))
		_, _ = io.WriteString(w, `{
			"candidates": [{"content": {"parts": [{"text": "ok"}]}, "finishReason": "STOP"}],
			"usageMetadata": {
				"promptTokenCount": 10,
				"candidatesTokenCount": 5,
				"thoughtsTokenCount": 3,
				"totalTokenCount": 18
			}
		}`)
	}))
	defer server.Close()

	provider, err := New(
		WithBaseURL(server.URL),
		WithVertex("proj", "us-central1"),
		WithSkipAuth(true),
	)
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "gemini-test")
	require.NoError(t, err)

	prompt := fantasy.Prompt{
		{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}}},
		{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{
			fantasy.ReasoningPart{
				Text:            "thinking",
				ProviderOptions: fantasy.ProviderOptions{Name: &ReasoningMetadata{Signature: "sig"}},
			},
			fantasy.ToolCallPart{ToolCallID: "call-1", ToolName: "do", Input: `{"x":1}`},
		}},
		{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{
			fantasy.ToolResultPart{
				ToolCallID: "call-1",
				Output:     fantasy.ToolResultOutputContentText{Text: "done"},
			},
		}},
	}

	resp, err := model.Generate(context.Background(), testCall(prompt))
	require.NoError(t, err)
	require.Equal(t, fantasy.FinishReasonStop, resp.FinishReason)

	require.Equal(t, "/v1beta1/projects/proj/locations/us-central1/publishers/google/models/gemini-test:generateContent", gotPath)
	require.Equal(t, "Bearer dummy-token", gotAuth)

	require.Len(t, gotBody.Contents, 3)
	assistant := gotBody.Contents[1]
	require.Equal(t, "model", assistant.Role)
	require.Len(t, assistant.Parts, 1)
	require.Empty(t, assistant.Parts[0].FunctionCall.ID, "Vertex rejects function call IDs")
	require.Equal(t, base64.StdEncoding.EncodeToString([]byte("sig")), assistant.Parts[0].ThoughtSignature)

	tool := gotBody.Contents[2]
	require.Equal(t, "user", tool.Role)
	require.Empty(t, tool.Parts[0].FunctionResponse.ID, "Vertex rejects function response IDs")
	require.Equal(t, "do", tool.Parts[0].FunctionResponse.Name)
	require.Equal(t, map[string]any{"result": "done"}, tool.Parts[0].FunctionResponse.Response)

	// Vertex reports thoughts disjointly (prompt + candidates + thoughts ==
	// total), so they are folded into output.
	require.Equal(t, int64(8), resp.Usage.OutputTokens)
	require.Equal(t, int64(3), resp.Usage.ReasoningTokens)
	require.Equal(t, int64(18), resp.Usage.TotalTokens)
}

func TestStreamGemini(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1beta/models/gemini-test:streamGenerateContent", r.URL.Path)
		require.Equal(t, "alt=sse", r.URL.RawQuery)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`{"candidates":[{"content":{"parts":[{"text":"think","thought":true}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"text":"hello","thoughtSignature":"c2ln"}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"do","args":{"a":1}}}]},"finishReason":"STOP"}]}`,
			`{"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":8,"thoughtsTokenCount":2,"totalTokenCount":20}}`,
		}
		for _, chunk := range chunks {
			_, _ = io.WriteString(w, "data: "+chunk+"\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer server.Close()

	provider, err := New(WithBaseURL(server.URL), WithGeminiAPIKey("test-key"))
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "gemini-test")
	require.NoError(t, err)

	stream, err := model.Stream(context.Background(), testCall(userPrompt("hi")))
	require.NoError(t, err)

	var parts []fantasy.StreamPart
	for part := range stream {
		parts = append(parts, part)
	}

	var types []fantasy.StreamPartType
	for _, part := range parts {
		types = append(types, part.Type)
	}
	require.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeReasoningStart,
		fantasy.StreamPartTypeReasoningDelta,
		fantasy.StreamPartTypeTextStart,
		fantasy.StreamPartTypeReasoningEnd,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeTextEnd,
		fantasy.StreamPartTypeToolInputStart,
		fantasy.StreamPartTypeToolInputDelta,
		fantasy.StreamPartTypeToolInputEnd,
		fantasy.StreamPartTypeToolCall,
		fantasy.StreamPartTypeFinish,
	}, types)

	reasoningEnd := parts[3]
	require.Equal(t, "sig", reasoningEnd.ProviderMetadata[Name].(*ReasoningMetadata).Signature)

	toolCall := parts[9]
	require.Equal(t, "do", toolCall.ToolCallName)
	require.JSONEq(t, `{"a":1}`, toolCall.ToolCallInput)

	finish := parts[10]
	require.Equal(t, fantasy.FinishReasonToolCalls, finish.FinishReason)
	require.Equal(t, int64(10), finish.Usage.OutputTokens)
	require.Equal(t, int64(2), finish.Usage.ReasoningTokens)
	require.Equal(t, int64(20), finish.Usage.TotalTokens)
}

func TestClaudeDelegatesToVertex(t *testing.T) {
	t.Parallel()

	var (
		gotPath string
		gotAuth string
		gotBody map[string]any
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		require.NoError(t, json.NewDecoder(r.Body).Decode(&gotBody))
		_, _ = io.WriteString(w, `{
			"id": "msg_1",
			"type": "message",
			"role": "assistant",
			"content": [{"type": "text", "text": "hi"}],
			"stop_reason": "end_turn",
			"usage": {"input_tokens": 1, "output_tokens": 2}
		}`)
	}))
	defer server.Close()

	provider, err := New(
		WithBaseURL(server.URL),
		WithVertex("proj", "us-central1"),
		WithSkipAuth(true),
	)
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "claude-3-5-sonnet")
	require.NoError(t, err)

	resp, err := model.Generate(context.Background(), testCall(userPrompt("hi")))
	require.NoError(t, err)
	require.Equal(t, "hi", resp.Content.Text())

	require.Equal(t, "/v1/projects/proj/locations/us-central1/publishers/anthropic/models/claude-3-5-sonnet:rawPredict", gotPath)
	require.Equal(t, "Bearer dummy-token", gotAuth)
	require.NotContains(t, gotBody, "model")
	require.Equal(t, "vertex-2023-10-16", gotBody["anthropic_version"])
}

func TestErrorMapping(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":400,"message":"input token count 100 exceeds maximum 50","status":"INVALID_ARGUMENT"}}`)
	}))
	defer server.Close()

	provider, err := New(WithBaseURL(server.URL), WithGeminiAPIKey("test-key"))
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "gemini-test")
	require.NoError(t, err)

	_, err = model.Generate(context.Background(), testCall(userPrompt("hi")))
	require.Error(t, err)

	providerErr, ok := err.(*fantasy.ProviderError)
	require.True(t, ok)
	require.Equal(t, http.StatusBadRequest, providerErr.StatusCode)
	require.Equal(t, "INVALID_ARGUMENT", providerErr.ErrorType)
	require.True(t, providerErr.ContextTooLargeErr)
	require.Equal(t, 100, providerErr.ContextUsedTokens)
	require.Equal(t, 50, providerErr.ContextMaxTokens)
	require.True(t, strings.Contains(providerErr.Message, "exceeds maximum"))
}
