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

// TestChatObjectGoldens replays the chat structured-output fixtures through the
// lite provider and compares the canonical object response and object stream
// against the SDK-captured goldens.
func TestChatObjectGoldens(t *testing.T) {
	for _, tc := range parity.ChatObjectCases() {
		t.Run(tc.Name, func(t *testing.T) {
			want, err := parity.ReadGoldenObjectResponse(filepath.Join("testdata", "chat_object_generate", tc.Name+".golden"))
			require.NoError(t, err)
			got := collectObjectResponse(t, liteChatObjectModel(t, tc.Mode, tc.JSON, "application/json"))
			assert.Equal(t, want, parity.CanonicalObjectResponse(got))

			wantStream, err := parity.ReadGoldenObjectStream(filepath.Join("testdata", "chat_object_stream", tc.Name+".golden"))
			require.NoError(t, err)
			gotStream := collectObjectStream(t, liteChatObjectModel(t, tc.Mode, tc.SSE, "text/event-stream"))
			assert.Equal(t, wantStream, parity.CanonicalObjectStream(gotStream))
		})
	}
}

func liteChatObjectModel(t *testing.T, mode fantasy.ObjectMode, body, contentType string) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)

	provider, err := openai.New(
		openai.WithAPIKey("test-key"),
		openai.WithBaseURL(server.URL),
		openai.WithObjectMode(mode),
	)
	require.NoError(t, err)

	model, err := provider.LanguageModel(context.Background(), "test-chat")
	require.NoError(t, err)
	return model
}
