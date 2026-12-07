//go:build !liteprovider && !nobedrock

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
	sdkanthropic "charm.land/fantasy/providers/anthropic"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/parity"
)

// TestCaptureAnthropicGoldens records the SDK provider output for the
// Anthropic Messages API fixtures. It only runs when CRUSH_UPDATE_GOLDEN is
// set, so CI never regenerates goldens implicitly.
func TestCaptureAnthropicGoldens(t *testing.T) {
	if os.Getenv("CRUSH_UPDATE_GOLDEN") == "" {
		t.Skip("set CRUSH_UPDATE_GOLDEN=1 to regenerate anthropic goldens")
	}

	for _, tc := range parity.AnthropicStreamCases() {
		t.Run(tc.Name, func(t *testing.T) {
			parts := collectStream(t, sdkAnthropicModel(t, tc.SSE))
			path := filepath.Join("testdata", "anthropic", tc.Name+".golden")
			require.NoError(t, parity.WriteGolden(path, parts))
		})
	}
}

func sdkAnthropicModel(t *testing.T, sse string) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, sse)
	}))
	t.Cleanup(server.Close)

	provider, err := sdkanthropic.New(
		sdkanthropic.WithAPIKey("test-key"),
		sdkanthropic.WithBaseURL(server.URL),
	)
	require.NoError(t, err)

	model, err := provider.LanguageModel(context.Background(), "claude-test")
	require.NoError(t, err)
	return model
}
