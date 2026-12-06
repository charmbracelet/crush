//go:build liteprovider

package openai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	_ fantasy.LanguageModel = languageModel{}
	_ fantasy.LanguageModel = responsesLanguageModel{}
	_ fantasy.Provider      = (*provider)(nil)
)

func ptr[T any](v T) *T {
	return &v
}

func newChatTestModel(t *testing.T, handler http.HandlerFunc, opts ...Option) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	options := append([]Option{WithAPIKey("test-key"), WithBaseURL(server.URL)}, opts...)
	p, err := New(options...)
	require.NoError(t, err)

	model, err := p.LanguageModel(context.Background(), "test-chat")
	require.NoError(t, err)
	return model
}

func newResponsesTestModel(t *testing.T, modelID string, handler http.HandlerFunc, opts ...Option) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	options := append([]Option{
		WithAPIKey("test-key"),
		WithBaseURL(server.URL),
		WithUseResponsesAPI(),
	}, opts...)
	p, err := New(options...)
	require.NoError(t, err)

	model, err := p.LanguageModel(context.Background(), modelID)
	require.NoError(t, err)
	return model
}

func sseHandler(fixture string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(fixture))
	}
}

func jsonHandler(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}
}

func collectStream(t *testing.T, model fantasy.LanguageModel, call fantasy.Call) []fantasy.StreamPart {
	t.Helper()

	stream, err := model.Stream(context.Background(), call)
	require.NoError(t, err)

	var parts []fantasy.StreamPart
	for part := range stream {
		parts = append(parts, part)
	}
	return parts
}

func partTypes(parts []fantasy.StreamPart) []fantasy.StreamPartType {
	types := make([]fantasy.StreamPartType, len(parts))
	for i, part := range parts {
		types[i] = part.Type
	}
	return types
}

func findPart(parts []fantasy.StreamPart, typ fantasy.StreamPartType) *fantasy.StreamPart {
	for i := range parts {
		if parts[i].Type == typ {
			return &parts[i]
		}
	}
	return nil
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

func assertWarning(t *testing.T, part *fantasy.StreamPart) {
	t.Helper()
	require.NotNil(t, part)
	assert.Equal(t, fantasy.StreamPartTypeWarnings, part.Type)
	require.NotEmpty(t, part.Warnings)
}
