package mcp

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestResourceTextJoinsSmallContents(t *testing.T) {
	t.Parallel()

	got := ResourceText([]*ResourceContents{
		{URI: "file:///a", Text: "first"},
		nil,
		{URI: "file:///b", Blob: []byte("second")},
		{URI: "file:///c"},
	}, t.TempDir())
	require.Equal(t, "first\nsecond", got)
	require.Equal(t, "", ResourceText(nil, t.TempDir()))
}

func TestResourceTextOmitsBinaryBlobs(t *testing.T) {
	t.Parallel()

	got := ResourceText([]*ResourceContents{
		{URI: "file:///img.png", MIMEType: "image/png", Blob: []byte{0x89, 'P', 'N', 'G', 0, 0xff}},
	}, t.TempDir())
	require.Equal(t, "[binary resource file:///img.png, image/png, 6 bytes omitted]", got)
}

func TestResourceTextCapsOversizedContents(t *testing.T) {
	t.Parallel()

	// Many parts that are each small must still be bounded as a whole.
	part := strings.Repeat("a line of resource text\n", 500)
	var contents []*ResourceContents
	for range 20 {
		contents = append(contents, &ResourceContents{URI: "file:///big", Text: part})
	}
	full := strings.TrimSuffix(strings.Repeat(part+"\n", 20), "\n")

	got := ResourceText(contents, t.TempDir())
	require.Less(t, len(got), len(full))

	marker := "full output: "
	require.Contains(t, got, marker)
	rest := got[strings.LastIndex(got, marker)+len(marker):]
	path := strings.Fields(strings.SplitN(rest, "\n", 2)[0])[0]
	require.True(t, filepath.IsAbs(path))

	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, full, string(saved))
}

// TestConnectListsResources checks a server's resources are known as soon as
// it is connected, and that a server that fails to list them, or never
// answers, still connects with its tools.
func TestConnectListsResources(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		// fail answers resources/list instead of the server, given a context
		// that ends with the test.
		fail func(context.Context) error
		want []string
	}{
		"lists them":    {nil, []string{"file:///notes.md"}},
		"fails":         {func(context.Context) error { return errors.New("boom") }, nil},
		"never answers": {func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			srv := mcp.NewServer(&mcp.Implementation{Name: "docs"}, nil)
			mcp.AddTool(srv, &mcp.Tool{Name: "search"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
				return &mcp.CallToolResult{}, nil, nil
			})
			srv.AddResource(&mcp.Resource{Name: "notes", URI: "file:///notes.md"}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{}, nil
			})
			srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
				return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
					if method == "resources/list" && tc.fail != nil {
						return nil, tc.fail(t.Context())
					}
					return next(ctx, method, req)
				}
			})
			httpSrv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
			t.Cleanup(func() { httpSrv.CloseClientConnections(); httpSrv.Close() })

			mgr := NewManager(config.NewTestStore(&config.Config{
				Options: &config.Options{},
				MCP:     config.MCPs{"docs": {Type: config.MCPHttp, URL: httpSrv.URL, Timeout: 1}},
			}))
			t.Cleanup(func() { _ = mgr.Close(context.Background()) })
			require.NoError(t, mgr.InitializeSingle(t.Context(), "docs"))

			info, ok := mgr.GetState("docs")
			require.True(t, ok)
			require.Equal(t, StateConnected, info.State)
			require.Equal(t, Counts{Tools: 1, Resources: len(tc.want)}, info.Counts)
			var got []string
			for _, r := range maps.Collect(mgr.Resources())["docs"] {
				got = append(got, r.URI)
			}
			require.Equal(t, tc.want, got)
		})
	}
}
