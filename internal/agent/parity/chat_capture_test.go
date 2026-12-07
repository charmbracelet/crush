//go:build !liteprovider

package parity_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"charm.land/fantasy"
	sdkopenai "charm.land/fantasy/providers/openai"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/parity"
)

// TestCaptureChatGoldens records the SDK provider output for the chat
// fixtures. It only runs when CRUSH_UPDATE_GOLDEN is set, so CI never
// regenerates goldens implicitly.
func TestCaptureChatGoldens(t *testing.T) {
	if os.Getenv("CRUSH_UPDATE_GOLDEN") == "" {
		t.Skip("set CRUSH_UPDATE_GOLDEN=1 to regenerate chat goldens")
	}

	for _, tc := range parity.ChatStreamCases() {
		t.Run(tc.Name, func(t *testing.T) {
			parts := collectStream(t, sdkChatModel(t, tc.SSE))
			path := filepath.Join("testdata", "chat", tc.Name+".golden")
			require.NoError(t, parity.WriteGolden(path, parts))
		})
	}
}

func sdkChatModel(t *testing.T, sse string) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, sse)
	}))
	t.Cleanup(server.Close)

	provider, err := sdkopenai.New(
		sdkopenai.WithAPIKey("test-key"),
		sdkopenai.WithBaseURL(server.URL),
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
