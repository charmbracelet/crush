package mcp

import (
	"context"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestGetPromptMessagesKeepsResources(t *testing.T) {
	t.Parallel()

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := mcp.NewServer(&mcp.Implementation{Name: "srv"}, nil)
	server.AddPrompt(&mcp.Prompt{Name: "review"}, func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{
			{Role: "user", Content: &mcp.TextContent{Text: "Review this:"}},
			{Role: "user", Content: &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///a.go", Text: "package a"}}},
			{Role: "assistant", Content: &mcp.TextContent{Text: "Sure."}},
		}}, nil
	})
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	client, err := mcp.NewClient(&mcp.Implementation{Name: "crush-test"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	sess := &ClientSession{ClientSession: client, cancel: cancel}
	t.Cleanup(func() { _ = sess.Close() })

	mgr := NewManager(config.NewTestStore(&config.Config{MCP: config.MCPs{"srv": {Type: config.MCPStdio}}}))
	mgr.sessions.Set("srv", sess)
	got, err := mgr.GetPromptMessages(t.Context(), "srv", "review", nil)
	require.NoError(t, err)
	require.Equal(t, []string{"Review this:", "package a"}, got)
}
