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

// TestCaptureResponsesObjectGoldens records the SDK provider output for the
// Responses API structured-output fixtures. It only runs when
// CRUSH_UPDATE_GOLDEN is set.
func TestCaptureResponsesObjectGoldens(t *testing.T) {
	if os.Getenv("CRUSH_UPDATE_GOLDEN") == "" {
		t.Skip("set CRUSH_UPDATE_GOLDEN=1 to regenerate responses object goldens")
	}

	for _, tc := range parity.ResponsesObjectCases() {
		t.Run(tc.Name, func(t *testing.T) {
			response := collectObjectResponse(t, sdkResponsesObjectModel(t, tc.Mode, tc.JSON, "application/json"))
			path := filepath.Join("testdata", "responses_object_generate", tc.Name+".golden")
			require.NoError(t, parity.WriteGoldenObjectResponse(path, response))

			parts := collectObjectStream(t, sdkResponsesObjectModel(t, tc.Mode, tc.SSE, "text/event-stream"))
			path = filepath.Join("testdata", "responses_object_stream", tc.Name+".golden")
			require.NoError(t, parity.WriteGoldenObjectStream(path, parts))
		})
	}
}

func sdkResponsesObjectModel(t *testing.T, mode fantasy.ObjectMode, body, contentType string) fantasy.LanguageModel {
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
		sdkopenai.WithUseResponsesAPI(),
		sdkopenai.WithObjectMode(mode),
	)
	require.NoError(t, err)

	model, err := provider.LanguageModel(context.Background(), "gpt-4o")
	require.NoError(t, err)
	return model
}
