package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// Crush has no roots, so servers must not be told that it does.
func TestCreateSession_DoesNotAnnounceRoots(t *testing.T) {
	t.Parallel()

	var announced atomic.Pointer[mcp.ClientCapabilities]
	srv := mcp.NewServer(&mcp.Implementation{Name: "srv"}, nil)
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if s, ok := req.GetSession().(*mcp.ServerSession); ok && method == "tools/list" {
				announced.Store(s.InitializeParams().Capabilities)
			}
			return next(ctx, method, req)
		}
	})
	httpSrv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(func() { httpSrv.CloseClientConnections(); httpSrv.Close() })

	mgr := NewManager(nil)
	sess, err := mgr.createSession(t.Context(), "srv", config.MCPConfig{Type: config.MCPHttp, URL: httpSrv.URL}, shellResolverWithPath(t, nil), false)
	require.NoError(t, err)
	t.Cleanup(func() { closeSession("srv", sess) })
	_, err = sess.ListTools(t.Context(), nil)
	require.NoError(t, err)

	require.NotNil(t, announced.Load())
	require.Nil(t, announced.Load().RootsV2) //nolint:staticcheck // Deprecated, which is why it must be absent.
}
