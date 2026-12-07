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

// TestCaptureAnthropicObjectGoldens records the SDK provider output for the
// Anthropic structured-output fixtures. It only runs when CRUSH_UPDATE_GOLDEN
// is set.
func TestCaptureAnthropicObjectGoldens(t *testing.T) {
	if os.Getenv("CRUSH_UPDATE_GOLDEN") == "" {
		t.Skip("set CRUSH_UPDATE_GOLDEN=1 to regenerate anthropic object goldens")
	}

	for _, tc := range parity.AnthropicObjectCases() {
		t.Run(tc.Name, func(t *testing.T) {
			response := collectObjectResponse(t, sdkAnthropicObjectModel(t, tc.Mode, tc.JSON, "application/json"))
			path := filepath.Join("testdata", "anthropic_object_generate", tc.Name+".golden")
			require.NoError(t, parity.WriteGoldenObjectResponse(path, response))

			parts := collectObjectStream(t, sdkAnthropicObjectModel(t, tc.Mode, tc.SSE, "text/event-stream"))
			path = filepath.Join("testdata", "anthropic_object_stream", tc.Name+".golden")
			require.NoError(t, parity.WriteGoldenObjectStream(path, parts))
		})
	}
}

func sdkAnthropicObjectModel(t *testing.T, mode fantasy.ObjectMode, body, contentType string) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)

	provider, err := sdkanthropic.New(
		sdkanthropic.WithAPIKey("test-key"),
		sdkanthropic.WithBaseURL(server.URL),
		sdkanthropic.WithObjectMode(mode),
	)
	require.NoError(t, err)

	model, err := provider.LanguageModel(context.Background(), "claude-test")
	require.NoError(t, err)
	return model
}
