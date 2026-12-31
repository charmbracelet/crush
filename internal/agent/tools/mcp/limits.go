package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const noAnswer = "did not answer"

// IsRequestTimeout reports whether a server did not answer a request in time.
// It goes by the text, which is all that is left of an error from a remote
// workspace.
func IsRequestTimeout(err error) bool {
	return err != nil && strings.Contains(err.Error(), "MCP server") && strings.Contains(err.Error(), noAnswer)
}

// limitRequests ends a request that the server named name does not answer in
// time. The error matches [context.DeadlineExceeded].
func limitRequests(name string, m config.MCPConfig, oauth *mcpoauth.Handler) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			limit, hint := requestLimit(ctx, method, m, oauth)
			if limit == 0 {
				return next(ctx, method, req)
			}
			timedOut := fmt.Errorf("MCP server %q "+noAnswer+" %s within %s%s: %w", name, method, limit, hint, context.DeadlineExceeded)
			ctx, cancel := context.WithCancelCause(ctx)
			defer cancel(nil)
			timer := time.AfterFunc(limit, func() { cancel(timedOut) })
			defer timer.Stop()
			if c, ok := ctx.Value(callKey{}).(*call); ok {
				c.limitTo(timer, limit)
			}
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
	if isCall(method) {
		return m.GetToolTimeout(), " (the user can raise its tool_timeout setting)"
	}
	switch method {
	case "tools/list", "prompts/list", "resources/list":
		if oauth.MaySignIn(ctx) {
			return config.DefaultMCPToolTimeout, ""
		}
		return mcpTimeout(m), " (the user can raise its timeout setting)"
	}
	return 0, ""
}

// isCall reports whether a request has the server do work, not just list it.
func isCall(method string) bool {
	return method == "tools/call" || method == "resources/read" || method == "prompts/get"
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
		defer func() { <-c.writing }()
		err := c.Connection.Write(ctx, msg)
		written <- err
		if err == nil && ctx.Err() != nil {
			c.cancel(ctx, msg)
		}
	}()
	select {
	case err := <-written:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// cancel tells the server not to run a call that went out after its caller was
// gone. The SDK does so as well, but only tries for a few seconds.
func (c stdioConn) cancel(ctx context.Context, msg jsonrpc.Message) {
	req, ok := msg.(*jsonrpc.Request)
	if !ok || !req.IsCall() {
		return
	}
	params, err := json.Marshal(mcp.CancelledParams{RequestID: req.ID.Raw(), Reason: ctx.Err().Error()})
	if err != nil {
		return
	}
	_ = c.Connection.Write(context.WithoutCancel(ctx), &jsonrpc.Request{Method: "notifications/cancelled", Params: params})
}

// staleList is a list of a server that could not be refreshed.
type staleList struct {
	name string
	kind string
}

// retryStaleLists refreshes the lists that the server named name did not
// answer in time, once it finishes a call.
func (mgr *Manager) retryStaleLists(name string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			result, err := next(ctx, method, req)
			if err == nil && isCall(method) {
				for _, kind := range listKinds {
					if retry, ok := mgr.stale.Take(staleList{name, kind}); ok {
						go retry()
					}
				}
			}
			return result, err
		}
	}
}
