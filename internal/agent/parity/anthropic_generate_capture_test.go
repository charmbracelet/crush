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

// TestCaptureAnthropicGenerateGoldens records the SDK provider output for the
// non-streaming Anthropic fixtures. It only runs when CRUSH_UPDATE_GOLDEN is
// set.
func TestCaptureAnthropicGenerateGoldens(t *testing.T) {
	if os.Getenv("CRUSH_UPDATE_GOLDEN") == "" {
		t.Skip("set CRUSH_UPDATE_GOLDEN=1 to regenerate anthropic generate goldens")
	}

	for _, tc := range parity.AnthropicGenerateCases() {
		t.Run(tc.Name, func(t *testing.T) {
			response := collectResponse(t, sdkAnthropicGenerateModel(t, tc.JSON))
			path := filepath.Join("testdata", "anthropic_generate", tc.Name+".golden")
			require.NoError(t, parity.WriteGoldenResponse(path, response))
		})
	}
}

func sdkAnthropicGenerateModel(t *testing.T, body string) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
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
