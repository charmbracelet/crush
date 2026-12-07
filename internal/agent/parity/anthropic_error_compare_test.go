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

// TestAnthropicErrorGoldens replays the non-streaming Anthropic HTTP error
// fixtures through the lite provider and compares the canonical error against
// the SDK-captured goldens.
func TestAnthropicErrorGoldens(t *testing.T) {
	for _, tc := range parity.AnthropicErrorCases() {
		t.Run(tc.Name, func(t *testing.T) {
			want, err := parity.ReadGoldenError(filepath.Join("testdata", "anthropic_error", tc.Name+".golden"))
			require.NoError(t, err)

			got := collectGenerateError(t, liteAnthropicErrorModel(t, tc))
			assert.Equal(t, want, parity.CanonicalError(got))
		})
	}
}

func liteAnthropicErrorModel(t *testing.T, tc parity.ErrorCase) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-123")
		w.WriteHeader(tc.Status)
		_, _ = io.WriteString(w, tc.Body)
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
