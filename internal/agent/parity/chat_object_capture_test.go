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

// TestCaptureChatObjectGoldens records the SDK provider output for the chat
// structured-output fixtures. It only runs when CRUSH_UPDATE_GOLDEN is set.
func TestCaptureChatObjectGoldens(t *testing.T) {
	if os.Getenv("CRUSH_UPDATE_GOLDEN") == "" {
		t.Skip("set CRUSH_UPDATE_GOLDEN=1 to regenerate chat object goldens")
	}

	for _, tc := range parity.ChatObjectCases() {
		t.Run(tc.Name, func(t *testing.T) {
			response := collectObjectResponse(t, sdkChatObjectModel(t, tc.Mode, tc.JSON, "application/json"))
			path := filepath.Join("testdata", "chat_object_generate", tc.Name+".golden")
			require.NoError(t, parity.WriteGoldenObjectResponse(path, response))

			parts := collectObjectStream(t, sdkChatObjectModel(t, tc.Mode, tc.SSE, "text/event-stream"))
			path = filepath.Join("testdata", "chat_object_stream", tc.Name+".golden")
			require.NoError(t, parity.WriteGoldenObjectStream(path, parts))
		})
	}
}

func sdkChatObjectModel(t *testing.T, mode fantasy.ObjectMode, body, contentType string) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)

	provider, err := sdkopenai.New(
		sdkopenai.WithAPIKey("test-key"),
		sdkopenai.WithBaseURL(server.URL),
		sdkopenai.WithObjectMode(mode),
	)
	require.NoError(t, err)

	model, err := provider.LanguageModel(context.Background(), "test-chat")
	require.NoError(t, err)
	return model
}
