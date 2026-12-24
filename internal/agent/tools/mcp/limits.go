package mcp

import (
	"context"
	"fmt"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// limitRequests ends a request that the server named name does not answer in
// time. The error matches [context.DeadlineExceeded].
func limitRequests(name string, m config.MCPConfig, oauth *mcpoauth.Handler) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			limit, hint := requestLimit(ctx, method, m, oauth)
			if limit == 0 {
				return next(ctx, method, req)
			}
			timedOut := fmt.Errorf("MCP server %q did not answer %s within %s%s: %w", name, method, limit, hint, context.DeadlineExceeded)
			ctx, cancel := context.WithTimeoutCause(ctx, limit, timedOut)
			defer cancel()
			result, err := next(ctx, method, req)
			if err != nil && context.Cause(ctx) == timedOut {
				return nil, timedOut
			}
			return result, err
		}
	}
}

// requestLimit returns how long a request may take, or zero for no limit, and
// how to change that.
func requestLimit(ctx context.Context, method string, m config.MCPConfig, oauth *mcpoauth.Handler) (time.Duration, string) {
	switch method {
	case "tools/call", "resources/read", "prompts/get":
		return m.GetToolTimeout(), " (the user can raise its tool_timeout setting)"
	case "tools/list", "prompts/list", "resources/list":
		if oauth.MaySignIn(ctx) {
			return config.DefaultMCPToolTimeout, ""
		}
		return mcpTimeout(m), " (the user can raise its timeout setting)"
	}
	return 0, ""
}

// stdioTransport lets requests end while the server is not reading, which the
// SDK's writes do not.
type stdioTransport struct {
	*mcp.CommandTransport
}

// unwrapTransport implements [transportWrapper].
func (t stdioTransport) unwrapTransport() mcp.Transport { return t.CommandTransport }

// Connect implements [mcp.Transport].
func (t stdioTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := t.CommandTransport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return stdioConn{conn, make(chan struct{}, 1)}, nil
}

type stdioConn struct {
	mcp.Connection
	writing chan struct{} // Full while a message is being written.
}

// Write returns when ctx ends. A message that is partly written by then still
// goes out whole, so the server can go on reading. One that waits for its turn
// is dropped.
func (c stdioConn) Write(ctx context.Context, msg jsonrpc.Message) error {
	select {
	case c.writing <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	written := make(chan error, 1)
	go func() {
		written <- c.Connection.Write(ctx, msg)
		<-c.writing
	}()
	select {
	case err := <-written:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
