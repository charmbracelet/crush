package sshaskpass

import (
	"encoding/json"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestUnscopedRequestHasNoPrompter guards against a request from a
// command no app tagged reaching any app's prompts.
func TestUnscopedRequestHasNoPrompter(t *testing.T) {
	t.Parallel()
	prompts := NewPrompts()
	defer RegisterScope("unscoped-test", prompts)()
	_ = prompts.Subscribe(t.Context())

	for _, scope := range []string{"", "closed"} {
		client, server := net.Pipe()
		go handleConnection(t.Context(), server)
		require.NoError(t, json.NewEncoder(client).Encode(socketRequest{Request: PromptRequest{Prompt: "password: "}, Scope: scope}))
		var resp socketResponse
		require.NoError(t, json.NewDecoder(client).Decode(&resp))
		require.Equal(t, ErrNoPrompter.Error(), resp.Error, "scope %q", scope)
		require.NoError(t, client.Close())
	}
	require.Empty(t, prompts.Pending())
}
