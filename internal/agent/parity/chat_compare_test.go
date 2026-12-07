//go:build liteprovider

package parity_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/openai"
	"github.com/charmbracelet/crush/internal/agent/parity"
)

// TestChatGoldens replays the chat fixtures through the lite provider and
// compares the canonical stream against the SDK-captured goldens.
func TestChatGoldens(t *testing.T) {
	for _, tc := range parity.ChatStreamCases() {
		t.Run(tc.Name, func(t *testing.T) {
			want, err := parity.ReadGolden(filepath.Join("testdata", "chat", tc.Name+".golden"))
			require.NoError(t, err)

			got := parity.Canonical(collectStream(t, liteChatModel(t, tc.SSE)))
			assert.Equal(t, want, got)
		})
	}
}

func liteChatModel(t *testing.T, sse string) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, sse)
	}))
	t.Cleanup(server.Close)

	provider, err := openai.New(
		openai.WithAPIKey("test-key"),
		openai.WithBaseURL(server.URL),
	)
	require.NoError(t, err)

	model, err := provider.LanguageModel(context.Background(), "test-chat")
	require.NoError(t, err)
	return model
}

func collectStream(t *testing.T, model fantasy.LanguageModel) []fantasy.StreamPart {
	t.Helper()

	stream, err := model.Stream(context.Background(), fantasy.Call{
		Prompt: fantasy.Prompt{fantasy.NewUserMessage("hi")},
	})
	require.NoError(t, err)

	var parts []fantasy.StreamPart
	for part := range stream {
		parts = append(parts, part)
	}
	return parts
}
