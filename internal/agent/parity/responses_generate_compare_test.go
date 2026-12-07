//go:build liteprovider

package parity_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/openai"
	"github.com/charmbracelet/crush/internal/agent/parity"
)

// TestResponsesGenerateGoldens replays the non-streaming Responses API
// fixtures through the lite provider and compares the canonical response
// against the SDK-captured goldens.
func TestResponsesGenerateGoldens(t *testing.T) {
	for _, tc := range parity.ResponsesGenerateCases() {
		t.Run(tc.Name, func(t *testing.T) {
			want, err := parity.ReadGoldenResponse(filepath.Join("testdata", "responses_generate", tc.Name+".golden"))
			require.NoError(t, err)

			response := collectResponse(t, liteResponsesGenerateModel(t, tc.JSON))
			assert.Equal(t, want, parity.CanonicalResponse(response))
		})
	}
}

func liteResponsesGenerateModel(t *testing.T, body string) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)

	provider, err := openai.New(
		openai.WithAPIKey("test-key"),
		openai.WithBaseURL(server.URL),
		openai.WithUseResponsesAPI(),
	)
	require.NoError(t, err)

	model, err := provider.LanguageModel(context.Background(), "gpt-4o")
	require.NoError(t, err)
	return model
}
