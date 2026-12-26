package agent

import (
	"context"
	"iter"
	"strings"
	"sync/atomic"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/fantasytest"
)

// Test doubles built on fantasy v2's Model interface. These replace the v1
// LanguageModel stubs the package's tests used before the v2 migration.

// textModel streams one text reply for every call.
func textModel(text string) *fantasytest.Fake {
	return &fantasytest.Fake{Reply: func(context.Context, int, *fantasy.Request) fantasytest.Turn {
		return textTurn(text)
	}}
}

// fakeModel records the context each Stream was called with and streams
// whatever its stream field yields; without one the stream is empty. Tests
// use it for raw event streams, raw errors and blocking on ctx.Done.
type fakeModel struct {
	streamCtx context.Context
	stream    func(yield func(fantasy.Event, error) bool)
}

func (f *fakeModel) Stream(ctx context.Context, _ *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	f.streamCtx = ctx
	return func(yield func(fantasy.Event, error) bool) {
		if f.stream == nil {
			return
		}
		f.stream(yield)
	}
}

// fakeTool is a v2 tool that records the context it ran with and returns a
// fixed result or error. It is wrapped in fantasyagent.Tool where the code under test
// takes Crush tools.
type fakeTool struct {
	name   string
	called bool
	gotCtx context.Context
	res    fantasyagent.Result
	err    error
}

func (f *fakeTool) run(ctx context.Context, _ fantasy.ToolCall) (fantasyagent.Result, error) {
	f.called = true
	f.gotCtx = ctx
	return f.res, f.err
}

// fakeAgentTool wraps a fakeTool in a fantasyagent.Tool with the given name.
func fakeAgentTool(f *fakeTool) fantasyagent.Tool {
	return fantasyagent.Tool{Name: f.name, Run: f.run}
}

// textTool builds a fantasyagent.Tool returning text.
func textTool(name, text string) fantasyagent.Tool {
	return fantasyagent.Tool{
		Name: name,
		Run: func(context.Context, fantasy.ToolCall) (fantasyagent.Result, error) {
			return fantasyagent.Text(text), nil
		},
	}
}

// toolResultText joins the text parts of a tool result.
func toolResultText(result fantasy.ToolResult) string {
	var b strings.Builder
	for _, p := range result.Parts {
		if p.Kind == fantasy.PartText {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// turnStream plays turn as the reply to req.
func turnStream(ctx context.Context, req *fantasy.Request, turn fantasytest.Turn) iter.Seq2[fantasy.Event, error] {
	return turn.Seq(ctx, "", req.Model, 0)
}

// errStream fails with err as it is, without classifying it the way
// [fantasytest.Turn] would.
func errStream(err error) iter.Seq2[fantasy.Event, error] {
	return func(yield func(fantasy.Event, error) bool) {
		yield(fantasy.Event{}, err)
	}
}

// finishStreamModel finishes every call with text.
type finishStreamModel struct{ text string }

func (m *finishStreamModel) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	return turnStream(ctx, req, textTurn(m.text))
}

// fastModel finishes every call at once.
type fastModel struct{}

func (fastModel) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	return turnStream(ctx, req, textTurn("title"))
}

// gatedStreamModel finishes every call with text, but holds the first one,
// once it has closed entered, until gate is closed.
type gatedStreamModel struct {
	text    string
	gate    chan struct{}
	entered chan struct{}
	calls   atomic.Int64
}

func (m *gatedStreamModel) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	if m.calls.Add(1) == 1 {
		close(m.entered)
		select {
		case <-m.gate:
		case <-ctx.Done():
		}
	}
	return turnStream(ctx, req, textTurn(m.text))
}

// probeTool is a tool that always succeeds.
func probeTool() fantasyagent.Tool {
	return fantasyagent.NewTool("probe", "Return a test result.", func(context.Context, struct{}) (string, error) {
		return "ok", nil
	})
}

// channelTestTool is a tool of the MCP server mcpName.
func channelTestTool(name, mcpName string) fantasyagent.Tool {
	tool := textTool(name, "ok")
	tool.Meta = mcpName
	return tool
}
