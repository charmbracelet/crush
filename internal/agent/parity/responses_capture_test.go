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

// TestCaptureResponsesGoldens records the SDK provider output for the
// Responses API fixtures. It only runs when CRUSH_UPDATE_GOLDEN is set, so CI
// never regenerates goldens implicitly.
func TestCaptureResponsesGoldens(t *testing.T) {
	if os.Getenv("CRUSH_UPDATE_GOLDEN") == "" {
		t.Skip("set CRUSH_UPDATE_GOLDEN=1 to regenerate responses goldens")
	}

	for _, tc := range parity.ResponsesStreamCases() {
		t.Run(tc.Name, func(t *testing.T) {
			parts := collectStream(t, sdkResponsesModel(t, tc.SSE))
			path := filepath.Join("testdata", "responses", tc.Name+".golden")
			require.NoError(t, parity.WriteGolden(path, parts))
		})
	}
}

func sdkResponsesModel(t *testing.T, sse string) fantasy.LanguageModel {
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
		sdkopenai.WithUseResponsesAPI(),
	)
	require.NoError(t, err)

	model, err := provider.LanguageModel(context.Background(), "gpt-4o")
	require.NoError(t, err)
	return model
}
