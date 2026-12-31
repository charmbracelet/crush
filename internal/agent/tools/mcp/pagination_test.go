package mcp

import (
	"context"
	"fmt"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// TestListsFollowNextCursor checks that tools, prompts and resources are read
// across every page, not only the first one.
func TestListsFollowNextCursor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	server := mcp.NewServer(&mcp.Implementation{Name: "paging"}, &mcp.ServerOptions{PageSize: 2})
	for i := 1; i <= 5; i++ {
		name := fmt.Sprintf("item_%d", i)
		mcp.AddTool(server, &mcp.Tool{Name: name}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
		server.AddPrompt(&mcp.Prompt{Name: name}, func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			return &mcp.GetPromptResult{}, nil
		})
		server.AddResource(&mcp.Resource{Name: name, URI: "mem://" + name}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{}, nil
		})
	}

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })

	clientCtx, cancel := context.WithCancel(ctx)
	clientSession, err := mcp.NewClient(&mcp.Implementation{Name: "crush-test"}, nil).Connect(clientCtx, clientTransport, nil)
	require.NoError(t, err)
	sess := &ClientSession{ClientSession: clientSession, cancel: cancel}
	t.Cleanup(func() { _ = sess.Close() })

	want := []string{"item_1", "item_2", "item_3", "item_4", "item_5"}

	tools, err := getTools(ctx, sess)
	require.NoError(t, err)
	require.Equal(t, want, names(tools, func(t *mcp.Tool) string { return t.Name }))

	prompts, err := getPrompts(ctx, sess)
	require.NoError(t, err)
	require.Equal(t, want, names(prompts, func(p *mcp.Prompt) string { return p.Name }))

	resources, err := getResources(ctx, sess)
	require.NoError(t, err)
	require.Equal(t, want, names(resources, func(r *mcp.Resource) string { return r.Name }))
}

func names[T any](items []*T, name func(*T) string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, name(item))
	}
	return out
}

// A server that ignores the cursor must not be asked for pages forever.
func TestListAllStopsAtARepeatedCursor(t *testing.T) {
	t.Parallel()
	asked := 0
	tools, err := listAll(func(string) ([]*mcp.Tool, string, error) {
		asked++
		return []*mcp.Tool{{Name: "only"}}, "2", nil
	}, func(t *mcp.Tool) string { return t.Name })
	require.NoError(t, err)
	require.Equal(t, 2, asked)
	require.Equal(t, []string{"only"}, names(tools, func(t *mcp.Tool) string { return t.Name }))
}
