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

// TestCaptureResponsesGenerateGoldens records the SDK provider output for the
// non-streaming Responses API fixtures. It only runs when CRUSH_UPDATE_GOLDEN
// is set.
func TestCaptureResponsesGenerateGoldens(t *testing.T) {
	if os.Getenv("CRUSH_UPDATE_GOLDEN") == "" {
		t.Skip("set CRUSH_UPDATE_GOLDEN=1 to regenerate responses generate goldens")
	}

	for _, tc := range parity.ResponsesGenerateCases() {
		t.Run(tc.Name, func(t *testing.T) {
			response := collectResponse(t, sdkResponsesGenerateModel(t, tc.JSON))
			path := filepath.Join("testdata", "responses_generate", tc.Name+".golden")
			require.NoError(t, parity.WriteGoldenResponse(path, response))
		})
	}
}

func sdkResponsesGenerateModel(t *testing.T, body string) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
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
