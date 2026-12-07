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

// TestCaptureAnthropicErrorGoldens records the SDK provider output for the
// non-streaming Anthropic HTTP error fixtures. It only runs when
// CRUSH_UPDATE_GOLDEN is set.
func TestCaptureAnthropicErrorGoldens(t *testing.T) {
	if os.Getenv("CRUSH_UPDATE_GOLDEN") == "" {
		t.Skip("set CRUSH_UPDATE_GOLDEN=1 to regenerate anthropic error goldens")
	}

	for _, tc := range parity.AnthropicErrorCases() {
		t.Run(tc.Name, func(t *testing.T) {
			err := collectGenerateError(t, sdkAnthropicErrorModel(t, tc))
			path := filepath.Join("testdata", "anthropic_error", tc.Name+".golden")
			require.NoError(t, parity.WriteGoldenError(path, err))
		})
	}
}

func sdkAnthropicErrorModel(t *testing.T, tc parity.ErrorCase) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-123")
		w.WriteHeader(tc.Status)
		_, _ = io.WriteString(w, tc.Body)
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
