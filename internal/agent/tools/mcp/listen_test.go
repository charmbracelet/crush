package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// TestInitializeSingle_Listen covers the request with which Crush asks a
// server to tell of changes to its lists. A server that never answers it works
// without, and used to stay at "starting" forever.
func TestInitializeSingle_Listen(t *testing.T) {
	t.Parallel()
	const name = "listen"
	addTool := func(server *mcp.Server, name string) {
		mcp.AddTool(server, &mcp.Tool{Name: name}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
	}
	// start connects to a server, whose answers to that request may never
	// come, and returns the result and a signal that the request arrived.
	start := func(ctx context.Context, t *testing.T, silent bool, timeout int) (*Manager, *mcp.Server, <-chan error, <-chan struct{}) {
		t.Helper()
		server := mcp.NewServer(&mcp.Implementation{Name: name}, nil)
		addTool(server, "one")
		handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
		asked := make(chan struct{}, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Mcp-Method") == "subscriptions/listen" {
				select {
				case asked <- struct{}{}:
				default:
				}
				if silent {
					<-t.Context().Done()
					return
				}
			}
			handler.ServeHTTP(w, r)
		}))
		t.Cleanup(srv.Close)
		t.Cleanup(srv.CloseClientConnections)
		mgr := NewManager(config.NewTestStore(&config.Config{MCP: config.MCPs{name: {Type: config.MCPHttp, URL: srv.URL, Timeout: timeout}}}))
		t.Cleanup(func() { _ = mgr.Close(context.Background()) })
		done := make(chan error, 1)
		go func() { done <- mgr.InitializeSingle(ctx, name) }()
		return mgr, server, done, asked
	}
	result := func(t *testing.T, done <-chan error) error {
		t.Helper()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			require.FailNow(t, "the server is still starting")
			return nil
		}
	}

	t.Run("never answered", func(t *testing.T) {
		t.Parallel()
		mgr, _, done, _ := start(t.Context(), t, true, 1)
		require.NoError(t, result(t, done))
		state, _ := mgr.GetState(name)
		require.Equal(t, StateConnected, state.State)
		require.Equal(t, 1, state.Counts.Tools)
	})

	t.Run("canceled", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		_, _, done, asked := start(ctx, t, true, 60)
		<-asked
		cancel()
		require.ErrorIs(t, result(t, done), context.Canceled)
	})

	t.Run("answered", func(t *testing.T) {
		t.Parallel()
		mgr, server, done, _ := start(t.Context(), t, false, 1)
		require.NoError(t, result(t, done))
		events := mgr.SubscribeEvents(t.Context())
		time.Sleep(1100 * time.Millisecond) // The timeout is for the answer only.
		addTool(server, "two")
		require.Eventually(t, func() bool {
			select {
			case ev := <-events:
				return ev.Payload.Type == EventToolsListChanged
			default:
				return false
			}
		}, 5*time.Second, time.Millisecond)
	})
}
