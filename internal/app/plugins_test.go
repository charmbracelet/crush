package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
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
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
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
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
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
	app := newRunTestApp(t, "http://127.0.0.1:1")
	host := pluginHost{app}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err := host.Do(ctx, lua.ListTools{})
	require.EqualError(t, err, "the agent did not start")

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

// lastReply returns which model replied last in a session, and what.
func lastReply(t *testing.T, app *App, sessionID string) string {
	t.Helper()
	msgs, err := app.Messages.List(t.Context(), sessionID)
	require.NoError(t, err)
	last := msgs[len(msgs)-1]
	return last.Provider + "/" + last.Model + ": " + last.Content().Text
}

// A request in the middle of a reload waits for the plugin that is to answer
// it, and nothing falls back to another model meanwhile.
func TestModelOfAPluginDuringAReload(t *testing.T) {
	app := newRunTestApp(t, newDoneServer(t), `
		crush.sleep(0.2) -- as if it asked a server for its models
		crush.provider("echo", { models = { { id = "echo-1" } }, run = function(request)
			return #request.tools == 0 and "A title" or "here"
		end })`)
	for _, slot := range []config.SelectedModelType{config.SelectedModelTypeLarge, config.SelectedModelTypeSmall} {
		require.NoError(t, app.config.UpdatePreferredModel(config.ScopeGlobal, slot, config.SelectedModel{Provider: "echo", Model: "echo-1"}))
	}
	require.NoError(t, app.InitCoderAgentNonInteractive(t.Context()))
	duringAReload := func(do func()) {
		t.Helper()
		done := make(chan struct{})
		go func() {
			defer close(done)
			app.Plugins.Reload(context.WithoutCancel(t.Context()))
		}()
		require.Eventually(t, func() bool { return app.Plugins.Reloading() && app.Plugins.Provider("echo") == nil }, 30*time.Second, time.Millisecond)
		do()
		<-done
	}

	model := app.Agent().Model()
	duringAReload(func() {
		_, err := model.Model.Generate(t.Context(), fantasy.Call{Prompt: fantasy.Prompt{fantasy.NewUserMessage("hi")}})
		require.NoError(t, err)
	})

	sess, err := app.CreateSession(t.Context(), agent.DefaultSessionName)
	require.NoError(t, err)
	duringAReload(func() {
		// Something else reloads the config just now.
		require.NoError(t, app.config.SetConfigField(config.ScopeGlobal, "options.notifications", "bell"))
		require.True(t, app.Config().IsModelAvailable("echo", "echo-1"))
		_, err = app.Agent().Run(t.Context(), sess.ID, "hello")
		require.NoError(t, err)
	})
	require.Equal(t, "echo/echo-1: here", lastReply(t, app, sess.ID))
	require.Eventually(t, func() bool {
		sess, err = app.Sessions.Get(t.Context(), sess.ID)
		return err == nil && sess.Title == "A title"
	}, 30*time.Second, 5*time.Millisecond)
}

// lateProvider adds a provider when it starts, once there is a file called go.
const lateProvider = `crush.on("start", function()
	while not crush.fs.exists("go") do crush.sleep(0.005) end
	crush.provider("late", { models = { { id = "late-1" } }, run = function() return "late here" end })
end)`

// letGo has lateProvider go on in a moment.
func letGo(app *App) {
	file := filepath.Join(app.config.WorkingDir(), "go")
	time.AfterFunc(50*time.Millisecond, func() { _ = os.WriteFile(file, nil, 0o644) })
}

// newLateModelApp is newRunTestApp for a user who has chosen a model that is
// not there yet when Crush starts.
func newLateModelApp(t *testing.T, provider string, plugins ...string) *App {
	t.Helper()
	app := newRunTestApp(t, newDoneServer(t), plugins...)
	require.NoError(t, app.config.UpdatePreferredModel(config.ScopeGlobal, config.SelectedModelTypeLarge, config.SelectedModel{Provider: provider, Model: provider + "-1"}))
	require.NoError(t, app.config.ReloadFromDisk(t.Context()))
	require.Equal(t, "mock-model", app.Config().Models[config.SelectedModelTypeLarge].Model)
	return app
}

// Another model can stand in for one that is not there yet, but no session
// stays with it.
func TestStandInForALateModel(t *testing.T) {
	app := newLateModelApp(t, "late", lateProvider)
	require.NoError(t, app.InitCoderAgent(t.Context()))
	fresh, err := app.CreateSession(t.Context(), agent.DefaultSessionName)
	require.NoError(t, err)
	resumed, err := app.CreateSession(t.Context(), agent.DefaultSessionName)
	require.NoError(t, err)
	_, err = app.Messages.Create(t.Context(), resumed.ID, message.CreateMessageParams{
		Role: message.Assistant, Provider: "late", Model: "late-1", Parts: []message.ContentPart{message.TextContent{Text: "from the last time"}},
	})
	require.NoError(t, err)

	for _, id := range []string{fresh.ID, resumed.ID} {
		_, err = app.Agent().Run(t.Context(), id, "one")
		require.NoError(t, err)
		require.Equal(t, "mock/mock-model: done", lastReply(t, app, id))
	}
	letGo(app)
	require.Eventually(t, func() bool { return app.Agent().Model().ModelCfg.Model == "late-1" }, 30*time.Second, 5*time.Millisecond)
	for _, id := range []string{fresh.ID, resumed.ID} {
		_, err = app.Agent().Run(t.Context(), id, "two")
		require.NoError(t, err)
		require.Equal(t, "late/late-1: late here", lastReply(t, app, id))
	}
	saved, err := os.ReadFile(config.GlobalConfigData())
	require.NoError(t, err)
	require.Equal(t, "late-1", gjson.GetBytes(saved, "models.large.model").String())

	// A request of a turn that goes on while plugins are loaded again waits
	// for the start handler too.
	require.NoError(t, os.Remove(filepath.Join(app.config.WorkingDir(), "go")))
	model := app.Agent().Model()
	app.Plugins.Reload(t.Context())
	require.Nil(t, app.Plugins.Provider("late"))
	letGo(app)
	_, err = model.Model.Generate(t.Context(), fantasy.Call{Prompt: fantasy.Prompt{fantasy.NewUserMessage("three")}})
	require.NoError(t, err)
}

// A run waits for its model, and does not quietly go to another one.
func TestRunOnALateModel(t *testing.T) {
	run := func(t *testing.T, app *App, model string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		err := app.RunNonInteractive(ctx, &out, "hello", model, "", "", true, "", false)
		return strings.TrimSpace(out.String()), err
	}
	t.Run("that the user selected", func(t *testing.T) {
		app := newLateModelApp(t, "late", lateProvider)
		letGo(app)
		out, err := run(t, app, "")
		require.NoError(t, err)
		require.Equal(t, "late here", out)
	})
	t.Run("that the command line names", func(t *testing.T) {
		app := newRunTestApp(t, newDoneServer(t), lateProvider)
		letGo(app)
		out, err := run(t, app, "late/late-1")
		require.NoError(t, err)
		require.Equal(t, "late here", out)
	})
	t.Run("without any other provider", func(t *testing.T) {
		app := newRunTestApp(t, newDoneServer(t), `crush.config.providers.mock.disable = true`, lateProvider)
		require.False(t, app.Config().IsConfigured())
		letGo(app)
		require.True(t, app.AwaitProvider(t.Context()))
		out, err := run(t, app, "late-1")
		require.NoError(t, err)
		require.Equal(t, "late here", out)
	})
	t.Run("that never comes", func(t *testing.T) {
		app := newLateModelApp(t, "gone", lateProvider)
		letGo(app)
		_, err := run(t, app, "")
		require.ErrorContains(t, err, "the selected model gone/gone-1 is not available")
		sessions, err := app.Sessions.List(t.Context())
		require.NoError(t, err)
		require.Empty(t, sessions)
		_, err = run(t, app, "gone/gone-1")
		require.ErrorContains(t, err, `"gone/gone-1" not found`)
		out, err := run(t, app, "mock-model")
		require.NoError(t, err)
		require.Equal(t, "done", out)
	})
	t.Run("without plugins", func(t *testing.T) {
		app := newLateModelApp(t, "gone")
		out, err := run(t, app, "")
		require.NoError(t, err)
		require.Equal(t, "done", out, "nothing could add the model, so another one has to do")
	})
	t.Run("only if it has to", func(t *testing.T) {
		app := newRunTestApp(t, newDoneServer(t), `crush.on("start", function() crush.sleep(600) end)`)
		start := time.Now()
		out, err := run(t, app, "")
		require.NoError(t, err)
		require.Equal(t, "done", out)
		require.Less(t, time.Since(start), 5*time.Second)
	})
}
