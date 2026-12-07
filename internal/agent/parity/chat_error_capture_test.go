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

// TestCaptureChatErrorGoldens records the SDK provider output for the
// non-streaming chat HTTP error fixtures. It only runs when CRUSH_UPDATE_GOLDEN
// is set.
func TestCaptureChatErrorGoldens(t *testing.T) {
	if os.Getenv("CRUSH_UPDATE_GOLDEN") == "" {
		t.Skip("set CRUSH_UPDATE_GOLDEN=1 to regenerate chat error goldens")
	}

	for _, tc := range parity.OpenAIErrorCases() {
		t.Run(tc.Name, func(t *testing.T) {
			err := collectGenerateError(t, sdkChatErrorModel(t, tc))
			path := filepath.Join("testdata", "chat_error", tc.Name+".golden")
			require.NoError(t, parity.WriteGoldenError(path, err))
		})
	}
}

func sdkChatErrorModel(t *testing.T, tc parity.ErrorCase) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-123")
		w.WriteHeader(tc.Status)
		_, _ = io.WriteString(w, tc.Body)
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
