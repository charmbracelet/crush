package mcp

import (
	"context"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// A tool failure is reported by the server as a normal reply with IsError
// set, so the fold must carry the flag whatever the content looks like.
func TestToolResultFromCallCarriesIsError(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		content []mcp.Content
		kind    string
	}{
		{"text", []mcp.Content{&mcp.TextContent{Text: "boom"}}, "text"},
		{"no content", nil, "text"},
		{"image", []mcp.Content{&mcp.ImageContent{Data: []byte("img"), MIMEType: "image/png"}}, "image"},
		{"audio", []mcp.Content{&mcp.AudioContent{Data: []byte("aud"), MIMEType: "audio/wav"}}, "media"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			failed := toolResultFromCall(&mcp.CallToolResult{Content: tt.content, IsError: true})
			require.Equal(t, tt.kind, failed.Type)
			require.True(t, failed.IsError)

			ok := toolResultFromCall(&mcp.CallToolResult{Content: tt.content})
			require.False(t, ok.IsError)
		})
	}
}

func TestRunToolReportsIsError(t *testing.T) {
	const name = "test-iserror"

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := mcp.NewServer(&mcp.Implementation{Name: "srv"}, nil)
	mcp.AddTool(
		server,
		&mcp.Tool{Name: "fail", Description: "always fails"},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: "no such record"}},
			}, nil, nil
		},
	)
	serverSession, err := server.Connect(context.Background(), serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	clientSession, err := mcp.NewClient(&mcp.Implementation{Name: "crush-test"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	sess := &ClientSession{ClientSession: clientSession, cancel: cancel}

	cfg := config.NewTestStore(&config.Config{
		MCP:     config.MCPs{name: {Type: config.MCPStdio}},
		Options: &config.Options{DataDirectory: t.TempDir()},
	})
	mgr := NewManager(cfg)

	mgr.sessions.Set(name, sess)
	t.Cleanup(func() {
		if s, ok := mgr.sessions.Take(name); ok {
			_ = s.Close()
		}
		mgr.states.Del(name)
	})

	got, err := mgr.RunTool(context.Background(), name, "fail", `{}`)
	require.NoError(t, err)
	require.True(t, got.IsError)
	require.Equal(t, "no such record", got.Content)
}
