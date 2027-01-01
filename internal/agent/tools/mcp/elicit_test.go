package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

const ageForm = `{"type":"object","properties":{"age":{"type":"integer"}},"required":["age"]}`

// asker runs a server in memory whose ask tool returns what the user answered.
type asker struct {
	mgr       *Manager
	questions question.Service
	calls     chan *mcp.CallToolRequest // Every round of a call.
	prompting chan struct{}             // A call of the prompt that never ends.
}

func newAsker(t *testing.T, version string, m config.MCPConfig, params *mcp.ElicitParams, canAnswer func(string) bool) *asker {
	t.Helper()
	a := &asker{questions: question.NewService(), calls: make(chan *mcp.CallToolRequest, 100), prompting: make(chan struct{}, 1)}
	server := mcp.NewServer(&mcp.Implementation{Name: "Crush"}, &mcp.ServerOptions{SupportedProtocolVersions: []string{version}})
	server.AddPrompt(&mcp.Prompt{Name: "wait"}, func(ctx context.Context, _ *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		a.prompting <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	// The SDK sends the older protocol's request where the client needs it.
	mcp.AddTool(server, &mcp.Tool{Name: "ask"}, func(_ context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		a.calls <- req
		res, ok := req.Params.InputResponses["q"].(*mcp.ElicitResult)
		if !ok {
			return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"q": params}}, nil, nil
		}
		content, err := json.Marshal(res.Content)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: res.Action + " " + string(content)}}}, nil, err
	})
	m.Type = config.MCPStdio
	a.mgr = NewManager(config.NewTestStore(&config.Config{
		Options: &config.Options{DataDirectory: t.TempDir()},
		MCP:     config.MCPs{"srv": m},
	}))
	if canAnswer != nil {
		a.mgr.SetPrompter(Prompter{
			Ask: a.questions.Ask,
			Root: func(_ context.Context, id string) string {
				if id == "subagent" {
					return "s1"
				}
				return id
			},
			CanAnswer: canAnswer,
			Connected: func() bool { return canAnswer("") },
		})
	}
	a.mgr.newTransport = func(context.Context, *config.ConfigStore, string, config.MCPConfig, config.VariableResolver) (mcp.Transport, *mcpoauth.Handler, error) {
		serverSide, clientSide := mcp.NewInMemoryTransports()
		_, err := server.Connect(context.Background(), serverSide, nil)
		return clientSide, nil, err
	}
	t.Cleanup(func() { _ = a.mgr.Close(context.Background()) })
	require.NoError(t, a.mgr.InitializeSingle(t.Context(), "srv"))
	session, _ := a.mgr.sessions.Get("srv")
	require.Equal(t, version, session.InitializeResult().ProtocolVersion)
	return a
}

type outcome struct {
	content string
	err     error
}

func (a *asker) call(ctx context.Context, session string) <-chan outcome {
	done := make(chan outcome, 1)
	go func() {
		res, err := a.mgr.RunTool(WithCaller(ctx, session, "call-"+session), "srv", "ask", "{}")
		if err == nil && res.IsError {
			err = errors.New(res.Content)
		}
		done <- outcome{res.Content, err}
	}()
	return done
}

// asked waits until n questions are open.
func (a *asker) asked(t *testing.T, n int) []question.Request {
	t.Helper()
	var pending []question.Request
	require.Eventually(t, func() bool { pending = a.questions.Pending(); return len(pending) == n }, 10*time.Second, time.Millisecond)
	return pending
}

func (a *asker) answer(req question.Request, text string) {
	a.questions.Answer(req.ID, []question.Answer{{QuestionID: req.Questions[0].ID, FillInText: text}})
}

func result(t *testing.T, done <-chan outcome) string {
	t.Helper()
	select {
	case o := <-done:
		require.NoError(t, o.err)
		return o.content
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the call never ended")
		return ""
	}
}

func anyone(string) bool { return true }

func TestElicit(t *testing.T) {
	t.Parallel()
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		start := func(t *testing.T, canAnswer func(string) bool) *asker {
			t.Parallel()
			return newAsker(t, version, config.MCPConfig{}, &mcp.ElicitParams{Message: "How old?", RequestedSchema: json.RawMessage(ageForm)}, canAnswer)
		}
		t.Run(version+"/accept after an invalid answer", func(t *testing.T) {
			a := start(t, anyone)
			done := a.call(t.Context(), "subagent")
			first := a.asked(t, 1)[0]
			require.Equal(t, "s1", first.SessionID, "a subagent's question goes to the chat the user sees")
			require.Equal(t, "call-subagent", first.ToolCallID)
			require.Equal(t, "srv", first.MCPServer, "not the name the server gives itself")
			a.answer(first, "old")
			require.Eventually(t, func() bool {
				p := a.questions.Pending()
				return len(p) == 1 && p[0].ID != first.ID
			}, 10*time.Second, time.Millisecond)
			second := a.asked(t, 1)[0]
			require.Contains(t, second.Questions[0].Description, "Please answer again")
			a.answer(second, "42")
			require.Equal(t, `accept {"age":42}`, result(t, done))
		})
		t.Run(version+"/decline", func(t *testing.T) {
			a := start(t, anyone)
			done := a.call(t.Context(), "s1")
			a.questions.Answer(a.asked(t, 1)[0].ID, nil)
			require.Equal(t, "decline null", result(t, done))
		})
		t.Run(version+"/cancel", func(t *testing.T) {
			a := start(t, anyone)
			done := a.call(t.Context(), "s1")
			a.questions.Cancel(a.asked(t, 1)[0].ID)
			require.Equal(t, "cancel null", result(t, done))
		})
		t.Run(version+"/a cancelled call closes its prompt", func(t *testing.T) {
			a := start(t, anyone)
			ctx, cancel := context.WithCancel(t.Context())
			done := a.call(ctx, "s1")
			a.asked(t, 1)
			cancel()
			a.asked(t, 0)
			select {
			case o := <-done:
				// The server's answer to the withdrawn question may still make it.
				if o.err != nil {
					require.ErrorIs(t, o.err, context.Canceled)
				} else {
					require.Equal(t, "cancel null", o.content)
				}
			case <-time.After(10 * time.Second):
				require.FailNow(t, "the call never ended")
			}
		})
		t.Run(version+"/nobody to answer", func(t *testing.T) {
			a := start(t, func(string) bool { return false })
			require.Equal(t, "cancel null", result(t, a.call(t.Context(), "s1")))
			if version >= "2026-07-28" {
				require.Nil(t, (<-a.calls).ClientCapabilities().Elicitation, "the server is told")
			}
		})
		t.Run(version+"/everyone who could answer leaves", func(t *testing.T) {
			var gone atomic.Bool
			a := start(t, func(string) bool { return !gone.Load() })
			one, two := a.call(t.Context(), "s1"), a.call(t.Context(), "s1")
			a.asked(t, 1) // The other waits for its turn.
			gone.Store(true)
			require.Equal(t, "cancel null", result(t, one))
			require.Equal(t, "cancel null", result(t, two))
		})
		t.Run(version+"/outside any session", func(t *testing.T) {
			a := start(t, anyone)
			require.Equal(t, "cancel null", result(t, a.call(t.Context(), "")))
		})
		t.Run(version+"/a prompt leaves the questions of others alone", func(t *testing.T) {
			a := start(t, anyone)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() { _, _ = a.mgr.GetPromptMessages(ctx, "srv", "wait", nil) }()
			<-a.prompting
			done := a.call(t.Context(), "s1")
			a.answer(a.asked(t, 1)[0], "1")
			require.Equal(t, `accept {"age":1}`, result(t, done))
		})
		t.Run(version+"/a null default is none", func(t *testing.T) {
			t.Parallel()
			a := newAsker(t, version, config.MCPConfig{}, &mcp.ElicitParams{Message: "m", RequestedSchema: json.RawMessage(`{"type":"object","properties":{"nick":{"type":"string","default":null}}}`)}, anyone)
			done := a.call(t.Context(), "s1")
			req := a.asked(t, 1)[0]
			require.NotContains(t, req.Questions[0].Description, "null")
			a.answer(req, "")
			require.Contains(t, []string{"accept {}", "accept null"}, result(t, done), "the field is left out")
		})
		t.Run(version+"/several sessions", func(t *testing.T) {
			a := start(t, anyone)
			one := a.call(t.Context(), "s1")
			first := a.asked(t, 1)[0]
			two := a.call(t.Context(), "s2")
			if version < "2026-07-28" {
				require.Equal(t, "cancel null", result(t, two), "it could be either session's")
				a.answer(first, "1")
				require.Equal(t, `accept {"age":1}`, result(t, one))
				return
			}
			for _, req := range a.asked(t, 2) {
				a.answer(req, map[string]string{"s1": "1", "s2": "2"}[req.SessionID])
			}
			require.Equal(t, `accept {"age":1}`, result(t, one))
			require.Equal(t, `accept {"age":2}`, result(t, two))
		})
		t.Run(version+"/capability", func(t *testing.T) {
			a := start(t, anyone)
			done := a.call(t.Context(), "s1")
			a.questions.Cancel(a.asked(t, 1)[0].ID)
			result(t, done)
			offered := (<-a.calls).ClientCapabilities().Elicitation
			require.NotNil(t, offered.Form)
			require.Nil(t, offered.URL)
		})
		t.Run(version+"/headless", func(t *testing.T) {
			a := start(t, nil)
			require.Error(t, (<-a.call(t.Context(), "s1")).err)
			require.Nil(t, (<-a.calls).ClientCapabilities().Elicitation)
		})
		t.Run(version+"/waiting does not use up the tool timeout", func(t *testing.T) {
			t.Parallel()
			a := newAsker(t, version, config.MCPConfig{ToolTimeout: new(1)}, &mcp.ElicitParams{Message: "m", RequestedSchema: json.RawMessage(ageForm)}, anyone)
			done := a.call(t.Context(), "s1")
			req := a.asked(t, 1)[0]
			time.Sleep(1500 * time.Millisecond)
			a.answer(req, "3")
			require.Equal(t, `accept {"age":3}`, result(t, done))
		})
	}
}

func TestElicitRefusesURLs(t *testing.T) {
	t.Parallel()
	a := newAsker(t, "2026-07-28", config.MCPConfig{}, &mcp.ElicitParams{Mode: "url", URL: "https://example.com", Message: "m"}, anyone)
	require.ErrorContains(t, (<-a.call(t.Context(), "s1")).err, "only supports form")
	require.Empty(t, a.questions.Pending())
}
