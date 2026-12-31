package mcp

import (
	"context"
	"fmt"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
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

func TestListAllEnds(t *testing.T) {
	t.Parallel()
	only := []*mcp.Tool{nil, {Name: "only"}}
	refused := &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "no such page"}
	for name, tt := range map[string]struct {
		list  func(asked int) ([]*mcp.Tool, string, error)
		asked int
		err   error
	}{
		"the same cursor":        {func(int) ([]*mcp.Tool, string, error) { return only, "2", nil }, 2, nil},
		"always a new cursor":    {func(asked int) ([]*mcp.Tool, string, error) { return only, fmt.Sprint(asked), nil }, maxListPages, nil},
		"a refused first page":   {func(int) ([]*mcp.Tool, string, error) { return nil, "", refused }, 1, refused},
		"an unanswered page":     {pages(only, context.DeadlineExceeded), 2, context.DeadlineExceeded},
		"a refused further page": {pages(only, refused), 2, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			asked := 0
			tools, err := listAll(func(string) ([]*mcp.Tool, string, error) {
				asked++
				return tt.list(asked)
			}, func(t *mcp.Tool) string { return t.Name })
			require.Equal(t, tt.asked, asked)
			if tt.err != nil {
				require.ErrorIs(t, err, tt.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []string{"only"}, names(tools, func(t *mcp.Tool) string { return t.Name }))
		})
	}
}

// pages answers with first, then with err.
func pages(first []*mcp.Tool, err error) func(asked int) ([]*mcp.Tool, string, error) {
	return func(asked int) ([]*mcp.Tool, string, error) {
		if asked == 1 {
			return first, "2", nil
		}
		return nil, "", err
	}
}
