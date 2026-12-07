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

// TestAnthropicGenerateGoldens replays the non-streaming Anthropic fixtures
// through the lite provider and compares the canonical response against the
// SDK-captured goldens.
func TestAnthropicGenerateGoldens(t *testing.T) {
	for _, tc := range parity.AnthropicGenerateCases() {
		t.Run(tc.Name, func(t *testing.T) {
			want, err := parity.ReadGoldenResponse(filepath.Join("testdata", "anthropic_generate", tc.Name+".golden"))
			require.NoError(t, err)

			response := collectResponse(t, liteAnthropicGenerateModel(t, tc.JSON))
			assert.Equal(t, want, parity.CanonicalResponse(response))
		})
	}
}

func liteAnthropicGenerateModel(t *testing.T, body string) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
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
