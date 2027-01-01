package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxAskRounds ends the questions to a client that never answers them well.
const maxAskRounds = 20

// answerCheck is how often to check that someone is still there to answer.
const answerCheck = time.Second

// Prompter is how servers ask the user for input.
type Prompter struct {
	// Ask shows questions and waits for the answers.
	Ask func(context.Context, question.Request) ([]question.Answer, error)
	// Root returns the session the user sees a session's work in.
	Root func(ctx context.Context, sessionID string) string
	// CanAnswer reports whether anyone is there to answer in a root session.
	CanAnswer func(sessionID string) bool
	// Connected reports whether anyone is left who could still come to answer.
	Connected func() bool
}

// SetPrompter lets servers ask the user for input. It must be called before
// any server starts, since they are told then. Without it they are told that
// they cannot ask.
func (mgr *Manager) SetPrompter(p Prompter) { mgr.prompter = &p }

type (
	callerKey struct{}
	callKey   struct{}
)

type caller struct{ session, toolCall string }

// WithCaller names the session and tool call that requests made with ctx are
// for, so that a server's questions about them are asked there.
func WithCaller(ctx context.Context, sessionID, toolCallID string) context.Context {
	return context.WithValue(ctx, callerKey{}, caller{sessionID, toolCallID})
}

// call is a request under way that its server may ask the user about.
type call struct {
	caller
	done <-chan struct{}

	mu     sync.Mutex
	asking int
	timer  *time.Timer // Ends the call. Nil if it has no limit.
	limit  time.Duration
}

type callSet = csync.Map[*call, struct{}]

// limitTo sets the timer that ends the call.
func (c *call) limitTo(timer *time.Timer, limit time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timer, c.limit = timer, limit
	if c.asking > 0 {
		timer.Stop()
	}
}

// pause stops the call's time limit while the user is asked. The server gets
// the whole limit again once every question is answered.
func (c *call) pause() (resume func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asking++
	if c.timer != nil {
		c.timer.Stop()
	}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.asking--
		if c.asking == 0 && c.timer != nil {
			c.timer.Reset(c.limit)
		}
	}
}

// canAsk reports whether someone is there to answer in a root session.
func (mgr *Manager) canAsk(sessionID string) bool {
	return mgr.prompter != nil && sessionID != "" && mgr.prompter.CanAnswer(sessionID)
}

// trackCalls keeps the calls under way on one connection in calls.
func (mgr *Manager) trackCalls(calls *callSet) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if mgr.prompter == nil || !isCall(method) {
				return next(ctx, method, req)
			}
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			c := &call{done: ctx.Done()}
			c.caller, _ = ctx.Value(callerKey{}).(caller)
			if c.session != "" {
				c.session = mgr.prompter.Root(ctx, c.session)
			}
			if !mgr.canAsk(c.session) {
				hideElicitation(req)
			}
			if c.session != "" { // Nobody is asked about one without, nor must it obscure the others.
				calls.Set(c, struct{}{})
				defer calls.Del(c)
			}
			return next(context.WithValue(ctx, callKey{}, c), method, req)
		}
	}
}

// hideElicitation tells the server that it cannot ask about this request, so
// it can do without. Only protocols since 2026-07-28 say so per request.
func hideElicitation(req mcp.Request) {
	meta := req.GetParams().GetMeta()
	data, err := json.Marshal(meta[mcp.MetaKeyClientCapabilities])
	if err != nil {
		return
	}
	var capabilities map[string]any
	if json.Unmarshal(data, &capabilities) != nil || capabilities == nil {
		return
	}
	delete(capabilities, "elicitation")
	meta[mcp.MetaKeyClientCapabilities] = capabilities
}

// dropNullDefaults removes the defaults that are null from the forms a server
// sends. The SDK would fill them in for fields left blank, which they do not fit.
func dropNullDefaults(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if params, ok := req.GetParams().(*mcp.ElicitParams); ok {
			schema, _ := params.RequestedSchema.(map[string]any)
			fields, _ := schema["properties"].(map[string]any)
			for _, field := range fields {
				if field, ok := field.(map[string]any); ok && field["default"] == nil {
					delete(field, "default")
				}
			}
		}
		return next(ctx, method, req)
	}
}

// callsAsking returns the calls a server's question may be about. Before
// protocol 2026-07-28 the question does not say, so it is any under way.
func callsAsking(ctx context.Context, calls *callSet) []*call {
	if c, ok := ctx.Value(callKey{}).(*call); ok {
		return []*call{c}
	}
	var asking []*call
	for c := range calls.Seq2() {
		asking = append(asking, c)
	}
	return asking
}

// elicit answers the questions of the server named name by asking the user.
func (mgr *Manager) elicit(name string, calls *callSet) func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
	return func(ctx context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		if mode := req.Params.Mode; mode != "" && mode != "form" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "client only supports form elicitation"}
		}
		form, err := newForm(name, req.Params)
		if err != nil {
			slog.Warn("Refused a form from an MCP server", "name", name, "error", err)
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: err.Error()}
		}

		asking := callsAsking(ctx, calls)
		var session, toolCall string
		for i, c := range asking {
			if i > 0 && c.session != session {
				// Asking in the wrong chat could leak one into the other.
				slog.Warn("Cancelled a question from an MCP server that is working for several sessions", "name", name)
				return &mcp.ElicitResult{Action: "cancel"}, nil
			}
			session = c.session
		}
		if !mgr.canAsk(session) {
			slog.Info("Cancelled a question from an MCP server that nobody is there to answer", "name", name)
			return &mcp.ElicitResult{Action: "cancel"}, nil
		}
		if len(asking) == 1 {
			toolCall = asking[0].toolCall
		}

		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		for _, c := range asking {
			defer c.pause()()
		}
		go func() {
			defer cancel()
			tick := time.NewTicker(answerCheck)
			defer tick.Stop()
			// Older servers may not withdraw the question of a cancelled call.
			for left := asking; len(left) > 0 && mgr.prompter.Connected(); {
				select {
				case <-left[0].done:
					left = left[1:]
				case <-tick.C:
				case <-ctx.Done():
					return
				}
			}
		}()

		for range maxAskRounds {
			answers, err := mgr.prompter.Ask(ctx, form.request(session, toolCall))
			if err != nil {
				if !errors.Is(err, question.ErrCancelled) && ctx.Err() == nil {
					slog.Error("Failed to ask an MCP server's question", "name", name, "error", err)
				}
				return &mcp.ElicitResult{Action: "cancel"}, nil
			}
			if action := form.answer(answers); action != "" {
				result := &mcp.ElicitResult{Action: action}
				if action == "accept" {
					result.Content = form.content
				}
				return result, nil
			}
		}
		return &mcp.ElicitResult{Action: "cancel"}, nil
	}
}
