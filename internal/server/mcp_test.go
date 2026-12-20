package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// TestMCPEndpoints_UnknownWorkspace guards against the MCP endpoints
// ignoring the workspace ID: each must resolve the workspace's own MCP
// clients and report an unknown workspace as 404 instead of answering
// with process-wide state.
func TestMCPEndpoints_UnknownWorkspace(t *testing.T) {
	t.Parallel()
	c := newTestController()

	for _, tc := range []struct {
		method  string
		path    string
		body    string
		handler http.HandlerFunc
	}{
		{http.MethodGet, "mcp/states", "", c.handleGetWorkspaceMCPStates},
		{http.MethodGet, "mcp/auth-url?name=srv", "", c.handleGetWorkspaceMCPAuthURL},
		{http.MethodPost, "mcp/refresh-prompts", `{"name":"srv"}`, c.handlePostWorkspaceMCPRefreshPrompts},
		{http.MethodPost, "mcp/refresh-resources", `{"name":"srv"}`, c.handlePostWorkspaceMCPRefreshResources},
		{http.MethodPost, "mcp/refresh-tools", `{"name":"srv"}`, c.handlePostWorkspaceMCPRefreshTools},
	} {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), tc.method,
				"/v1/workspaces/nope/"+tc.path, strings.NewReader(tc.body))
			req.SetPathValue("id", "nope")
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			tc.handler(rec, req)
			require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
		})
	}
}

// TestMCPRefreshEndpoints_ReportFailures checks refresh is 200 on success, 409 for an unknown server and 500 on a failed list.
func TestMCPRefreshEndpoints_ReportFailures(t *testing.T) {
	t.Parallel()
	const name = "refresh-probe"

	// The server fails every list call once failing is set, after the
	// initial connect has listed successfully.
	var failing atomic.Bool
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: name}, &mcpsdk.ServerOptions{
		Capabilities: &mcpsdk.ServerCapabilities{
			Prompts:   &mcpsdk.PromptCapabilities{},
			Resources: &mcpsdk.ResourceCapabilities{},
			Tools:     &mcpsdk.ToolCapabilities{},
		},
	})
	srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			if failing.Load() && strings.HasSuffix(method, "/list") {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "boom"}
			}
			return next(ctx, method, req)
		}
	})
	httpSrv := httptest.NewServer(mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server {
		return srv
	}, nil))
	t.Cleanup(func() { httpSrv.CloseClientConnections(); httpSrv.Close() })

	cfg := config.NewTestStore(&config.Config{
		Options: &config.Options{},
		MCP:     config.MCPs{name: {Type: config.MCPHttp, URL: httpSrv.URL}},
	})
	mgr := mcp.NewManager(cfg)
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	require.NoError(t, mgr.InitializeSingle(t.Context(), name))
	require.Eventually(t, func() bool {
		info, ok := mgr.GetState(name)
		return ok && info.State == mcp.StateConnected
	}, 10*time.Second, 20*time.Millisecond, "MCP server never connected")

	c := newTestController()
	ws := installSyntheticWorkspace(t, c)
	ws.App = &app.App{MCPManager: mgr}
	ws.Cfg = cfg

	post := func(t *testing.T, handler http.HandlerFunc, path, server string) *httptest.ResponseRecorder {
		t.Helper()
		body := `{"name":"` + server + `"}`
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
			"/v1/workspaces/"+ws.ID+"/"+path, strings.NewReader(body))
		req.SetPathValue("id", ws.ID)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}
	endpoints := []struct {
		path    string
		handler http.HandlerFunc
	}{
		{"mcp/refresh-prompts", c.handlePostWorkspaceMCPRefreshPrompts},
		{"mcp/refresh-resources", c.handlePostWorkspaceMCPRefreshResources},
		{"mcp/refresh-tools", c.handlePostWorkspaceMCPRefreshTools},
	}

	// Every endpoint refreshes a known server and rejects an unknown one
	// before the list failure below leaves the server in error.
	for _, ep := range endpoints {
		rec := post(t, ep.handler, ep.path, name)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", ep.path, rec.Body.String())

		rec = post(t, ep.handler, ep.path, "nope")
		require.Equal(t, http.StatusConflict, rec.Code, "%s: %s", ep.path, rec.Body.String())
		var perr proto.Error
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &perr))
		require.Contains(t, perr.Message, "nope")
	}

	failing.Store(true)
	rec := post(t, c.handlePostWorkspaceMCPRefreshPrompts, "mcp/refresh-prompts", name)
	require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "boom")
	info, ok := mgr.GetState(name)
	require.True(t, ok)
	require.Equal(t, mcp.StateError, info.State)
}
