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

// TestResponsesGoldens replays the Responses API fixtures through the lite
// provider and compares the canonical stream against the SDK-captured goldens.
func TestResponsesGoldens(t *testing.T) {
	for _, tc := range parity.ResponsesStreamCases() {
		t.Run(tc.Name, func(t *testing.T) {
			want, err := parity.ReadGolden(filepath.Join("testdata", "responses", tc.Name+".golden"))
			require.NoError(t, err)

			got := parity.Canonical(collectStream(t, liteResponsesModel(t, tc.SSE)))
			assert.Equal(t, want, got)
		})
	}
}

func liteResponsesModel(t *testing.T, sse string) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, sse)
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
