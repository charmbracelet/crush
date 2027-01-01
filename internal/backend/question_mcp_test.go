package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// An MCP server's question outlives its client's switch to another session, but
// not the last client.
func TestMCPQuestionWaitsWhileAClientIsConnected(t *testing.T) {
	xdgIsolated(t)
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		s := mcp.NewServer(&mcp.Implementation{Name: "asker"}, nil)
		mcp.AddTool(s, &mcp.Tool{Name: "ask"}, func(_ context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			if res, ok := req.Params.InputResponses["q"].(*mcp.ElicitResult); ok {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: res.Action}}}, nil, nil
			}
			return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"q": &mcp.ElicitParams{
				Message: "Name?", RequestedSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`),
			}}}, nil, nil
		})
		return s
	}, nil))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	b := New(t.Context(), nil, "", func() {})
	b.DisableWorkspaceAutoClose() // Closing the workspace would end the question as well.
	t.Cleanup(func() { _ = b.ShutdownWorkspaces(context.Background()) })
	cwd, client := t.TempDir(), newClientID(t)
	cfg := fmt.Sprintf(`{"mcp": {"srv": {"type": "http", "url": %q}}}`, srv.URL)
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "crush.json"), []byte(cfg), 0o644))
	ws, _, err := b.CreateWorkspace(protoWS(cwd, t.TempDir(), client))
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		info, ok := ws.MCPManager.GetState("srv")
		return ok && info.State == mcptools.StateConnected
	}, 10*time.Second, 5*time.Millisecond)

	chat, err := ws.Sessions.Create(t.Context(), "chat")
	require.NoError(t, err)
	subagent, err := ws.Sessions.CreateTaskSession(t.Context(), "call", chat.ID, "subagent")
	require.NoError(t, err)
	require.NoError(t, b.AttachClient(ws.ID, client))
	require.NoError(t, b.SetCurrentSession(t.Context(), ws.ID, client, chat.ID))
	done := make(chan string, 1)
	go func() {
		res, err := ws.MCPManager.RunTool(mcptools.WithCaller(t.Context(), subagent.ID, "call"), "srv", "ask", "{}")
		done <- fmt.Sprint(res.Content, err)
	}()
	require.Eventually(t, func() bool { return len(ws.Questions.Pending()) == 1 }, 10*time.Second, 5*time.Millisecond)
	require.Equal(t, chat.ID, ws.Questions.Pending()[0].SessionID, "a subagent asks in the chat that started it")

	stillAsks := func(after string) {
		t.Helper()
		select {
		case got := <-done:
			require.Failf(t, "the question ended", "after %s: %s", after, got)
		case <-time.After(1500 * time.Millisecond): // Longer than it takes to notice.
		}
	}
	require.NoError(t, b.SetCurrentSession(t.Context(), ws.ID, client, "another"))
	stillAsks("a switch")
	b.DetachClient(ws.ID, client)
	stillAsks("a dropped connection, which may come back")
	require.NoError(t, b.RetireClient(client))
	select {
	case got := <-done:
		require.Equal(t, "cancel<nil>", got)
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the question outlived the last client")
	}
}
