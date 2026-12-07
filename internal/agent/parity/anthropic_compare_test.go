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

	"github.com/charmbracelet/crush/internal/agent/liteprovider/anthropic"
	"github.com/charmbracelet/crush/internal/agent/parity"
)

// TestAnthropicGoldens replays the Anthropic Messages API fixtures through the
// lite provider and compares the canonical stream against the SDK-captured
// goldens.
func TestAnthropicGoldens(t *testing.T) {
	for _, tc := range parity.AnthropicStreamCases() {
		t.Run(tc.Name, func(t *testing.T) {
			want, err := parity.ReadGolden(filepath.Join("testdata", "anthropic", tc.Name+".golden"))
			require.NoError(t, err)

			got := parity.Canonical(collectStream(t, liteAnthropicModel(t, tc.SSE)))
			assert.Equal(t, want, got)
		})
	}
}

func liteAnthropicModel(t *testing.T, sse string) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, sse)
	}))
	t.Cleanup(server.Close)

	provider, err := anthropic.New(
		anthropic.WithAPIKey("test-key"),
		anthropic.WithBaseURL(server.URL),
	)
	require.NoError(t, err)

	model, err := provider.LanguageModel(context.Background(), "claude-test")
	require.NoError(t, err)
	return model
}
