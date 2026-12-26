package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/stretchr/testify/require"
)

// newDoneServer is an OpenAI-compatible server that answers "done".
func newDoneServer(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if err := streamReply(w, scriptedDelta{Role: "assistant", Content: "done"}, "stop"); err != nil {
			t.Errorf("stream reply: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestRunOnAModelOfAPlugin(t *testing.T) {
	app := newRunTestApp(t, newDoneServer(t), `
		crush.provider("echo", { models = { { id = "echo-1" } }, run = function(request, reply)
			reply:text("You said ")
			return request.messages[#request.messages].text
		end })`)
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, app.RunNonInteractive(ctx, &out, "hello", "echo/echo-1", "", "", true, "", false))
	require.Contains(t, out.String(), "You said hello")
}

// Plugins start before the agent does, so what they ask it on start waits.
func TestPluginAsksAModelOnStart(t *testing.T) {
	app := newRunTestApp(t, newDoneServer(t), `
		local text, failure
		crush.on("start", function() text, failure = crush.llm("hi") end)
		crush.on("what.came", function(ev)
			while not (text or failure) do crush.sleep(0.001) end
			ev.text, ev.failure = text, failure
		end)`)
	time.Sleep(20 * time.Millisecond)
	require.NoError(t, app.InitCoderAgentNonInteractive(t.Context()))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ev := app.Plugins.Emit(ctx, "what.came", "", lua.Event{})
	require.Equal(t, "done", ev["text"], ev["failure"])
}

// What a plugin adds while it runs is there for its next line.
func TestPluginUsesTheProviderItJustAdded(t *testing.T) {
	app := newRunTestApp(t, newDoneServer(t), `
		crush.on("add.ask", function(ev)
			crush.provider("late", { models = { { id = "late-1" } }, run = function() return "here" end })
			ev.text, ev.failure = crush.llm("hi", { model = "late/late-1" })
		end)`)
	require.NoError(t, app.InitCoderAgentNonInteractive(t.Context()))
	ev := app.Plugins.Emit(t.Context(), "add.ask", "", lua.Event{})
	require.Equal(t, "here", ev["text"], ev["failure"])
}

// The models on offer follow the providers that plugins add and remove, and so
// does the one in use.
func TestProvidersOfPluginsComeAndGo(t *testing.T) {
	app := newRunTestApp(t, newDoneServer(t), `
		local handle
		crush.on("late.add", function()
			handle = crush.provider("late", { models = { { id = "late-1" } }, run = function() end })
		end)
		crush.on("late.remove", function() handle.remove() end)`)
	require.NoError(t, app.InitCoderAgentNonInteractive(t.Context()))
	events := app.Events(t.Context())
	change := func(event string, there bool) {
		t.Helper()
		app.Plugins.Emit(t.Context(), event, "", lua.Event{})
		timeout := time.After(30 * time.Second)
		for {
			select {
			case ev := <-events:
				// One may still be about what was before.
				if _, ok := ev.Payload.(CatalogsRefreshedMsg); ok && app.Config().IsModelAvailable("late", "late-1") == there {
					return
				}
			case <-timeout:
				t.Fatalf("nobody heard of %s", event)
			}
		}
	}
	uses := func(model string) {
		t.Helper()
		require.Eventually(t, func() bool { return app.Agent().Model().ModelCfg.Model == model }, 30*time.Second, time.Millisecond)
	}

	change("late.add", true)
	require.NoError(t, app.config.UpdatePreferredModel(config.ScopeGlobal, config.SelectedModelTypeLarge, config.SelectedModel{Provider: "late", Model: "late-1"}))
	uses("late-1")
	change("late.remove", false)
	uses("mock-model")
	change("late.add", true)
	uses("late-1")
}

// Shutting down takes the providers away as well, but that is no reason to
// load the config once more.
func TestClosingThePluginsLeavesTheModelsAlone(t *testing.T) {
	app := newRunTestApp(t, newDoneServer(t), `
		local handle = crush.provider("p", { models = { { id = "m" } }, run = function() end })
		crush.on("stop", function() handle.remove() crush.sleep(0.3) end)`)
	app.Plugins.Close()
	require.True(t, app.Config().IsModelAvailable("p", "m"))
}

// toolCoordinator is a coordinator that plugins can use.
type toolCoordinator struct{ initFakeCoordinator }

func (*toolCoordinator) ListTools(context.Context) ([]lua.ToolInfo, error) {
	return []lua.ToolInfo{{Name: "bash"}}, nil
}

func (*toolCoordinator) AskModel(context.Context, lua.LLM) (string, error) { return "", nil }

func (*toolCoordinator) CallTool(_ context.Context, call lua.CallTool) (lua.ToolOutput, error) {
	return lua.ToolOutput{Text: call.Name + " ran"}, nil
}

// Plugins start before the agent, and may ask for its tools right away.
func TestPluginsWaitForTheAgentsTools(t *testing.T) {
	t.Parallel()
	app := &App{}
	host := pluginHost{app}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err := host.Do(ctx, lua.ListTools{})
	require.ErrorIs(t, err, context.DeadlineExceeded)

	time.AfterFunc(20*time.Millisecond, func() {
		app.agentInitMu.Lock()
		defer app.agentInitMu.Unlock()
		app.AgentCoordinator = &toolCoordinator{}
	})
	tools, err := host.Do(t.Context(), lua.ListTools{})
	require.NoError(t, err)
	require.Equal(t, []lua.ToolInfo{{Name: "bash"}}, tools)
	out, err := host.Do(t.Context(), lua.CallTool{Name: "bash"})
	require.NoError(t, err)
	require.Equal(t, lua.ToolOutput{Text: "bash ran"}, out)

	_, err = host.Do(t.Context(), 5)
	require.EqualError(t, err, "the app can't handle a int")
}
