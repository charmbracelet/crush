package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/require"
)

// pluginApp is an app with a plugin and a provider that does as the last
// prompt says: "bash:x" runs x in bash, "agent:x" gives a subagent the prompt
// x, "wait" never ends, and it answers anything else with "re: " and the
// prompt.
type pluginApp struct {
	*App
	ui *luatest.Fake

	mu   sync.Mutex
	sent []string
}

func newPluginApp(t *testing.T, source string) *pluginApp {
	t.Helper()
	p := &pluginApp{ui: &luatest.Fake{NoUI: true}}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return // canceled while it was being sent
		}
		var request struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.Contains(string(body), "Generate a concise title") {
			_ = streamReply(w, scriptedDelta{Role: "assistant", Content: "A title"}, "stop")
			return
		}
		p.mu.Lock()
		p.sent = append(p.sent, string(body))
		p.mu.Unlock()
		last := request.Messages[len(request.Messages)-1]
		var prompt string
		if json.Unmarshal(last.Content, &prompt) != nil {
			var parts []struct{ Text string }
			_ = json.Unmarshal(last.Content, &parts)
			for _, part := range parts {
				prompt += part.Text
			}
		}
		if task, ok := strings.CutPrefix(prompt, "agent:"); ok && last.Role == "user" {
			input, _ := json.Marshal(agent.AgentParams{Prompt: task, Access: "write"})
			_ = streamReply(w, toolCallReply(agent.AgentToolName, input), "tool_calls")
			return
		}
		if command, ok := strings.CutPrefix(prompt, "bash:"); ok && last.Role == "user" {
			input, _ := json.Marshal(map[string]string{"command": command, "description": "test"})
			_ = streamReply(w, toolCallReply("bash", input), "tool_calls")
			return
		}
		if prompt == "wait" {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		_ = streamReply(w, scriptedDelta{Role: "assistant", Content: "re: " + strings.TrimSpace(prompt)}, "stop")
	}))
	t.Cleanup(provider.Close)

	p.App = newRunTestApp(t, provider.URL)
	p.load(t, source, p.ui)
	p.Permissions = permission.NewPermissionService(p.config.WorkingDir(), nil, permissionHooks{plugins: p.Plugins})
	p.tellPluginsMode(t.Context())
	return p
}

// requests returns the bodies of the requests that the model got so far.
func (p *pluginApp) requests() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.sent)
}

// load runs source as the app's plugin. As in the app, the host is there before
// the plugin starts, or what that asks for first would go to the fake one.
func (p *pluginApp) load(t *testing.T, source string, ui *luatest.Fake) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "test.lua")
	require.NoError(t, os.WriteFile(file, []byte(`
		crush.on("test.eval", function(ev)
			local results = { pcall(assert(loadstring(ev.code))) }
			ev.results = {}
			for i = 1, 3 do ev.results[i] = results[i] == nil and "nil" or results[i] end
		end)
	`+source), 0o644))
	p.Plugins = lua.NewManager(lua.Options{
		Files: func() []string { return []string{file} }, WorkingDir: p.config.WorkingDir(),
		DataDir: t.TempDir(), GlobalDataDir: t.TempDir(), Interactive: !ui.NoUI,
	})
	if !ui.NoUI {
		p.Plugins.AttachUI(ui)
	}
	p.Plugins.AttachHost(pluginHost{p.App})
	p.Plugins.Load(t.Context())
	t.Cleanup(p.Plugins.Close)
	require.NoError(t, p.Plugins.Plugins()[0].Err)
	p.Plugins.Start()
}

// eval runs Lua code in the plugin and returns its first two results. "nil"
// stands for nil.
func (p *pluginApp) eval(t *testing.T, code string) (any, any) {
	t.Helper()
	results, _ := p.Plugins.Emit(t.Context(), "test.eval", "", lua.Event{"code": code})["results"].([]any)
	require.Len(t, results, 3, code)
	require.Equal(t, true, results[0], "%s: %v", code, results[1])
	return results[1], results[2]
}

// open starts a session, as the UI does, with a coordinator for a UI.
func (p *pluginApp) open(t *testing.T) string {
	t.Helper()
	require.NoError(t, p.InitCoderAgent(t.Context()))
	sess, err := p.CreateSession(t.Context(), "New Session")
	require.NoError(t, err)
	p.ReportCurrentSession(sess.ID)
	return sess.ID
}

// chat returns the transcript of a session, one line per message.
func (p *pluginApp) chat(t *testing.T, sessionID string) string {
	t.Helper()
	require.NoError(t, p.Messages.FlushAll(t.Context()))
	msgs, err := p.Messages.List(t.Context(), sessionID)
	require.NoError(t, err)
	var lines []string
	for _, msg := range msgs {
		line := string(msg.Role) + ":" + msg.Content().Text
		if msg.FinishReason() == message.FinishReasonCanceled {
			line += "(canceled)"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func (p *pluginApp) waitIdle(t *testing.T, sessionID string) {
	t.Helper()
	require.Eventually(t, func() bool { return !p.Agent().IsSessionBusy(sessionID) }, 30*time.Second, time.Millisecond)
}

func TestPluginSendsPrompts(t *testing.T) {
	p := newPluginApp(t, `held = true crush.on("prompt", function() while held do crush.sleep(0.001) end end)`)
	id := p.open(t)
	require.NoError(t, os.WriteFile(filepath.Join(p.config.WorkingDir(), "notes.txt"), []byte("in the notes"), 0o644))

	// It returns at once, and counts as busy from then on. What comes after
	// waits for its turn.
	busy, _ := p.eval(t, `
		crush.agent.tell("for one")
		assert(crush.agent.send("one", { files = "notes.txt" }))
		crush.agent.tell("for two")
		assert(crush.agent.busy())
		assert(crush.agent.send("two"))
		held = false
		assert(crush.agent.wait())
		return crush.agent.busy()`)
	require.Equal(t, false, busy)
	msgs, err := p.Messages.List(t.Context(), id)
	require.NoError(t, err)
	var notes []string
	for _, msg := range msgs {
		if msg.Role == message.User {
			notes = append(notes, msg.Content().Text+"|"+msg.Content().Context)
		}
	}
	require.Len(t, notes, 2)
	require.Equal(t, "one|<system_reminder>\nfor one\n</system_reminder>\n\n", notes[0])
	require.True(t, strings.HasPrefix(notes[1], "two|") && strings.HasSuffix(notes[1], "<system_reminder>\nfor two\n</system_reminder>\n\n"), notes[1])
	require.Contains(t, p.requests()[0], "in the notes")

	for code, want := range map[string]string{
		`return crush.agent.send(" ")`:                        "prompt is empty",
		`return crush.agent.send("x", { session = "nope" })`:  "there is no session nope",
		`return crush.agent.send("x", { files = "missing" })`: "can't attach " + filepath.Join(p.config.WorkingDir(), "missing"),
		`return crush.agent.send("x", { files = "." })`:       "it is not a file",
	} {
		result, why := p.eval(t, code)
		require.Equal(t, "nil", result, code)
		require.Contains(t, why, want, code)
	}
	require.Len(t, strings.Split(p.chat(t, id), "user:"), 3, "nothing of that was sent")
}

// A handler that answers each prompt with another one gets to do that once.
func TestPluginAnswersItsOwnPrompts(t *testing.T) {
	p := newPluginApp(t, `crush.on("prompt", function() crush.agent.send("Now run the tests.") end)`)
	id := p.open(t)
	_, err := p.Agent().Run(t.Context(), id, "hello")
	require.NoError(t, err)
	require.NoError(t, p.pluginPrompts.wait(t.Context()))
	p.waitIdle(t, id)
	require.Equal(t, 2, strings.Count(p.chat(t, id), "user:"), p.chat(t, id))
}

// Plugins send what commands print, which may have secrets in it.
func TestPluginSendsNoSecrets(t *testing.T) {
	secret := "ghp_" + strings.Repeat("c3D4", 9)
	p := newPluginApp(t, `crush.on("test.send", function(ev) crush.agent.send("The tests say GITHUB_TOKEN=`+secret+`") end)`)
	id := p.open(t)
	p.Plugins.Emit(t.Context(), "test.send", "", nil)
	require.NoError(t, p.pluginPrompts.wait(t.Context()))
	require.Contains(t, p.chat(t, id), "The tests say GITHUB_TOKEN=[REDACTED:github-token#")
	require.NotContains(t, p.chat(t, id), secret)
}

// Only so many prompts wait for the agent, however a plugin sends them.
func TestPluginFloodsTheAgent(t *testing.T) {
	p := newPluginApp(t, `
		sent, why = 0, nil
		local function send()
			local ok, message = crush.agent.send("more")
			if ok then sent = sent + 1 else why = message end
		end
		crush.on("prompt", function(ev) if ev.plugin and not stopped then crush.spawn(send) end end)
		crush.on("test.send", send)`)
	id := p.open(t)
	go func() { _, _ = p.Agent().Run(context.Background(), id, "wait") }()
	require.Eventually(t, func() bool { return len(p.requests()) == 1 }, 30*time.Second, time.Millisecond)

	// Each prompt brings the next, until there is no more room.
	p.Plugins.Emit(t.Context(), "test.send", "", nil)
	require.Eventually(t, func() bool {
		sent, why := p.eval(t, `return sent, why`)
		return sent == float64(maxWaitingPrompts) && why == "20 prompts are waiting in this session already"
	}, 30*time.Second, 5*time.Millisecond)

	// Esc is the end of all of them.
	p.Agent().Cancel(id)
	p.waitIdle(t, id)
	require.Len(t, p.requests(), 1)
	_, _ = p.eval(t, `stopped = true return assert(crush.agent.send("there is room again"))`)
	require.NoError(t, p.pluginPrompts.wait(t.Context()))
}

// A plugin that has the agent go on after each turn stops when the user does.
func TestPluginStopsWithTheUser(t *testing.T) {
	p := newPluginApp(t, `
		ends = {}
		crush.on("turn_end", function(ev)
			ends[#ends + 1] = ev.reason
			crush.agent.send(#ends < 3 and "go on" or "wait")
		end)`)
	id := p.open(t)
	go func() { _, _ = p.Agent().Run(context.Background(), id, "go") }()
	require.Eventually(t, func() bool { return len(p.requests()) == 4 }, 30*time.Second, time.Millisecond)
	p.Agent().Cancel(id)
	require.NoError(t, p.pluginPrompts.wait(t.Context()))
	p.waitIdle(t, id)
	ends, _ := p.eval(t, `return table.concat(ends, " ")`)
	require.Equal(t, "done done done canceled", ends)
	require.Len(t, p.requests(), 4)
}

func TestPluginStopsTheAgent(t *testing.T) {
	p := newPluginApp(t, ``)
	id := p.open(t)
	_, _ = p.eval(t, `
		assert(crush.agent.send("wait"))
		while #crush.session.messages() < 2 do crush.sleep(0.005) end
		assert(crush.agent.stop())
		assert(crush.agent.wait())`)
	require.Equal(t, "user:wait\nassistant:(canceled)", p.chat(t, id))
}

func TestPluginAndModels(t *testing.T) {
	p := newPluginApp(t, `
		crush.on("model_change", function(ev) changes = (changes or "") .. ev.provider .. "/" .. ev.model .. ";" end)`)
	// No model is set up, so there is nothing to wait for.
	p.config.Config().Models = nil
	result, why := p.eval(t, `return crush.agent.model()`)
	require.Equal(t, []any{"nil", errNoAgent.Error()}, []any{result, why})
	require.NoError(t, p.config.ReloadFromDisk(t.Context()))

	providers := p.config.Config().Providers
	mock, _ := providers.Get("mock")
	second := mock
	second.ID, second.Models = "second", append(mock.Models[:1:1], mock.Models[0])
	second.Models[1].ID, second.Models[1].Name = "org/fast", "Fast"
	providers.Set("second", second)

	// The model is there before a session is.
	require.NoError(t, p.InitCoderAgent(t.Context()))
	result, _ = p.eval(t, `return crush.agent.model()`)
	require.Equal(t, map[string]any{"provider": "mock", "model": "mock-model", "name": "Mock", "context_window": 200000.0}, result)

	id := p.open(t)
	for name, want := range map[string]string{
		"nope":                `there is no model "nope"; crush models lists them`,
		"mock/nope":           `there is no model "mock/nope"; crush models lists them`,
		"":                    `there is no model ""; crush models lists them`,
		"mock-model":          `model "mock-model" is there from `,
		"second/org/fast#low": `there is no model "second/org/fast#low"; crush models lists them`,
	} {
		result, why = p.eval(t, `return crush.agent.use_model("`+name+`")`)
		require.Equal(t, "nil", result, name)
		require.Contains(t, why, want, name)
	}
	result, why = p.eval(t, `return crush.agent.use_model("org/fast", { effort = "high" })`)
	require.Equal(t, []any{"nil", `model "org/fast" does not support reasoning effort`}, []any{result, why})
	result, why = p.eval(t, `return crush.agent.use_model("org/fast", { session = "nope" })`)
	require.Equal(t, []any{"nil", "there is no session nope"}, []any{result, why})

	_, _ = p.eval(t, `assert(crush.agent.use_model("ORG/fast"))`)
	result, _ = p.eval(t, `return crush.agent.model().model`)
	require.Equal(t, "org/fast", result)
	model, err := p.Agent().SessionModel(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, "second", model.ModelCfg.Provider)
	require.Eventually(t, func() bool {
		changes, _ := p.eval(t, `return changes`)
		return changes == "second/org/fast;"
	}, 30*time.Second, 5*time.Millisecond)
	require.Equal(t, "mock-model", p.config.Config().Models[config.SelectedModelTypeLarge].Model, "the user's config is theirs")
}

func TestPluginAndModes(t *testing.T) {
	p := newPluginApp(t, `crush.on("mode_change", function(ev) changes = (changes or "") .. ev.mode .. ";" end)`)
	id := p.open(t)
	for _, mode := range []string{"plan", "auto", "yolo", "sysadmin", "code"} {
		_, _ = p.eval(t, `assert(crush.agent.set_mode("`+mode+`"))`)
		result, _ := p.eval(t, `return crush.agent.mode()`)
		require.Equal(t, mode, result)
		require.Equal(t, mode == "plan", p.Agent().MainAgent() == config.AgentPlan)
	}
	require.Equal(t, permission.PermissionModeNormal, p.Permissions.PermissionMode())
	require.Eventually(t, func() bool {
		result, _ := p.eval(t, `return changes`)
		return result == "plan;auto;yolo;sysadmin;code;"
	}, 30*time.Second, 5*time.Millisecond)

	// Planning is for another agent, which can't take over a running turn.
	_, _ = p.eval(t, `assert(crush.agent.send("wait"))`)
	result, why := p.eval(t, `return crush.agent.set_mode("plan")`)
	require.Equal(t, "nil", result)
	require.Contains(t, why, "the agent is busy")
	_, _ = p.eval(t, `assert(crush.agent.set_mode("yolo") and crush.agent.stop())`)
	p.waitIdle(t, id)
}

func TestPluginAndSessions(t *testing.T) {
	p := newPluginApp(t, `
		crush.on({ "session_start" }, function(ev) started = (started or 0) + 1 assert(ev.source == "startup") end)`)
	result, _ := p.eval(t, `return crush.session.current()`)
	require.Equal(t, "nil", result)
	require.NoError(t, p.InitCoderAgent(t.Context()))
	for _, code := range []string{`crush.session.messages()`, `crush.session.rename("x")`, `crush.session.fork()`, `crush.agent.compact()`} {
		result, why := p.eval(t, "return "+code)
		require.Equal(t, []any{"nil", "no session is open"}, []any{result, why}, code)
	}

	id := p.open(t)
	_, _ = p.eval(t, `assert(crush.agent.send("bash:echo tea") and crush.agent.wait())`)
	result, _ = p.eval(t, `
		local lines = {}
		for _, msg in ipairs(crush.session.messages()) do
			local line = msg.role .. ":" .. msg.text
			for _, call in ipairs(msg.tool_calls) do line = line .. call.name .. " " .. call.input.command end
			for _, result in ipairs(msg.tool_results) do line = line .. result.name .. " " .. tostring(result.error) .. " " .. result.text:sub(1, 3) end
			if msg.role == "assistant" then assert(msg.model == "mock-model" and msg.provider == "mock") end
			assert(msg.created > 1e9 and #msg.id > 10)
			lines[#lines + 1] = line
		end
		return table.concat(lines, "|"):sub(1, 90)`)
	require.Equal(t, "user:bash:echo tea|assistant:bash echo tea|tool:bash false tea|assistant:re: tea", strings.TrimSpace(strings.SplitN(result.(string), "\n", 2)[0]))

	result, _ = p.eval(t, `local s = crush.session.current() assert(s.id == "`+id+`" and s.messages == 4 and s.context > 0 and s.tokens.input > 0) return crush.session.rename("Tea")`)
	require.Equal(t, true, result)
	result, _ = p.eval(t, `
		local msgs = crush.session.messages()
		local copy = assert(crush.session.fork(nil, { before = msgs[4].id }))
		assert(crush.session.current().id == "`+id+`", "a fork is not opened")
		assert(copy.messages == 3 and copy.title == "Tea (fork)")
		return copy.id`)
	require.Equal(t, "user:bash:echo tea\nassistant:\ntool:", p.chat(t, result.(string)))

	// Newest first, and only the user's own.
	_, err := p.Sessions.CreateTaskSession(t.Context(), "m$$c", id, "a subagent's")
	require.NoError(t, err)
	result, _ = p.eval(t, `local list = crush.session.list() return #list .. list[1].title .. list[2].title`)
	require.Contains(t, []string{"2Tea (fork)Tea", "2TeaTea (fork)"}, result)

	for code, want := range map[string]string{
		`crush.session.messages("nope")`:               "there is no session nope",
		`crush.session.rename("x", "nope")`:            "there is no session nope",
		`crush.session.rename("  ")`:                   "title is required",
		`crush.session.delete("nope")`:                 "there is no session nope",
		`crush.session.open("nope")`:                   "there is no session nope",
		`crush.session.open("` + id + `")`:             "there is no UI",
		`crush.session.open("m$$c")`:                   "session m$$c belongs to a subagent",
		`crush.agent.send("x", { session = "m$$c" })`:  "session m$$c belongs to a subagent",
		`crush.session.fork("nope")`:                   "there is no session nope",
		`crush.session.fork(nil, { before = "nope" })`: "there is no message nope in the session",
	} {
		result, why := p.eval(t, "return "+code)
		require.Equal(t, "nil", result, code)
		require.Contains(t, why, want, code)
	}

	_, _ = p.eval(t, `
		local new = assert(crush.session.new("  Coffee "))
		assert(new.title == "Coffee" and new.messages == 0)
		assert(crush.session.delete(new.id))`)
	require.Eventually(t, func() bool {
		result, _ = p.eval(t, `return started`)
		return result == 3.0
	}, 30*time.Second, 5*time.Millisecond)
	_, err = p.Sessions.Get(t.Context(), id)
	require.NoError(t, err)
}

// What a plugin did in a session is there for it to find when the session
// goes on, and in copies of it.
func TestPluginFindsWhatItDid(t *testing.T) {
	p := newPluginApp(t, `crush.chat.card("deploy", function(data) return data.env end)`)
	id := p.open(t)
	_, err := p.Messages.Create(t.Context(), id, message.CreateMessageParams{Role: message.Tool, Parts: []message.ContentPart{
		message.ToolResult{ToolCallID: "c", Name: "count", Content: "two", Metadata: `{"data":{"n":2},"more":1}`},
	}})
	require.NoError(t, err)
	result, _ := p.eval(t, `
		assert(crush.chat.add("deploy", { env = "prod" }))
		local copy = assert(crush.session.fork())
		local msgs = crush.session.messages(copy.id)
		local card = msgs[2].card
		return msgs[1].tool_results[1].data.n .. msgs[2].role .. card.plugin .. card.kind .. card.data.env`)
	require.Equal(t, "2plugintestdeployprod", result)
}

// In the TUI a new session is on screen, and the current one, by the time the
// plugin goes on.
func TestPluginOpensSessionsInTheUI(t *testing.T) {
	p := newPluginApp(t, ``)
	ui := &luatest.Fake{}
	p.load(t, `
		crush.on("start", function()
			-- The agent comes after the plugins, and this waits for it.
			assert(crush.agent.send("from the start"))
			assert(crush.agent.send("and on"))
			crush.agent.wait()
			crush.notify("idle")
		end)`, ui)
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, p.InitCoderAgent(t.Context()))
	ui.WaitMessages(t, "idle")

	sessions, err := p.Sessions.List(t.Context())
	require.NoError(t, err)
	require.Len(t, sessions, 1, "both prompts went to the session of the first")
	id := sessions[0].ID
	require.Equal(t, id, p.Plugins.Session())
	require.Contains(t, ui.Requests(), lua.OpenSession{ID: id})
	require.Contains(t, ui.Requests(), lua.SendPrompt{Plugin: "test", Text: "and on", Session: id})
	require.Contains(t, p.chat(t, id), "user:from the start\n")

	result, _ := p.eval(t, `local new = crush.session.new() assert(crush.session.current().id == new.id) return new.id`)
	require.NotEqual(t, id, result)
	require.Contains(t, ui.Requests(), lua.OpenSession{ID: result.(string)})
	result, _ = p.eval(t, `assert(crush.session.open("`+id+`")) return crush.session.current().id`)
	require.Equal(t, id, result)

	result, _ = p.eval(t, `assert(crush.session.delete("`+id+`")) return crush.session.current()`)
	require.Equal(t, "nil", result)
	id = p.open(t)

	_, _ = p.eval(t, `assert(crush.agent.set_mode("yolo") and crush.agent.use_model("mock-model")) return true`)
	require.Contains(t, ui.Requests(), lua.SetMode{Mode: "yolo"})
	require.Contains(t, ui.Requests(), lua.UseModel{Name: "mock-model", Session: id})
}

// On a server there is no UI that shows a new session. A prompt that starts
// one each time costs money for what nobody ever sees.
func TestPluginPromptsWithoutAUI(t *testing.T) {
	p := newPluginApp(t, `
		crush.on("turn_end", function(ev)
			round = (round or 0) + 1
			if round < 3 then assert(crush.agent.send("round " .. round)) end
		end)`)
	require.NoError(t, p.InitCoderAgent(t.Context()))
	sess, err := p.CreateSession(t.Context(), "New Session")
	require.NoError(t, err)
	_, err = p.Agent().Run(t.Context(), sess.ID, "go")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(p.chat(t, sess.ID), "re: round 2") }, 30*time.Second, 5*time.Millisecond)

	// Nothing says which session this is for, so it gets a new one, and what
	// comes after that goes there too.
	result, _ := p.eval(t, `
		assert(crush.session.current() == nil)
		assert(crush.agent.send("one") and crush.agent.wait())
		assert(crush.agent.send("two") and crush.agent.wait())
		return crush.session.current().id`)
	id := result.(string)
	require.Equal(t, "user:one\nassistant:re: one\nuser:two\nassistant:re: two", p.chat(t, id))
	sessions, err := p.Sessions.List(t.Context())
	require.NoError(t, err)
	require.Len(t, sessions, 2)

	// Once that is gone, it is no place for a prompt anymore.
	require.NoError(t, p.DeleteSession(t.Context(), id))
	result, _ = p.eval(t, `return crush.session.current()`)
	require.Equal(t, "nil", result)
}

// A plugin that a turn waits for can work the agent and the sessions, and
// what would wait for that same turn fails rather than hang.
func TestHandlersThatHoldUpTheAgent(t *testing.T) {
	p := newPluginApp(t, `
		crush.on("pre_tool_use", function(ev)
			assert(crush.agent.busy())
			assert(#crush.session.messages(ev.session) >= 2)
			assert(crush.agent.send("sent by a handler"))
			answers = {}
			for _, call in ipairs {
				function() return crush.agent.wait() end,
				function() return crush.session.delete(ev.session) end,
				function() return crush.agent.compact() end,
			} do
				local ok, why = call()
				answers[#answers + 1] = tostring(ok) .. " " .. tostring(why)
			end
			ev:allow()
		end)
		crush.on("turn_end", function(ev)
			if ends then return end
			ends = true
			assert(crush.agent.send("sent at the end"))
		end)`)
	id := p.open(t)
	_, err := p.Agent().Run(t.Context(), id, "bash:echo tea")
	require.NoError(t, err)
	p.waitIdle(t, id)
	// It starts a turn, or joins the one of the handler's prompt.
	require.Eventually(t, func() bool {
		_, reply, _ := strings.Cut(p.chat(t, id), "user:sent at the end\n")
		return strings.Contains(reply, "sent at the end")
	}, 30*time.Second, 5*time.Millisecond)
	require.Contains(t, p.chat(t, id), "user:sent by a handler")
	result, _ := p.eval(t, `return table.concat(answers, "|")`)
	require.Equal(t, "nil "+errHeldUp.Error()+"|nil "+errHeldUp.Error()+"|nil "+agent.ErrSessionBusy.Error(), result)
}

func TestPluginsHearOfSubagents(t *testing.T) {
	p := newPluginApp(t, `
		log = {}
		local function add(ev, what) log[#log + 1] = (ev.session:find("$$", 1, true) and "sub " or "main ") .. what end
		crush.on("turn_start", function(ev) add(ev, "start") end)
		crush.on("turn_end", function(ev) add(ev, "end") end)
		crush.on("request", function(ev) add(ev, "request") end)
		crush.on("message", function(ev) if ev.done then add(ev, ev.role) end end)
		crush.on("pre_tool_use", function(ev) add(ev, ev.tool) end)
		crush.on("pre_tool_use:bash", function(ev)
			-- The main session waits for its subagent, and so for this.
			held = select(2, crush.agent.wait())
			ev:deny("not even a subagent")
		end)`)
	// Only a run without a UI waits for its subagents.
	require.NoError(t, p.InitCoderAgentNonInteractive(t.Context()))
	sess, err := p.CreateSession(t.Context(), "New Session")
	require.NoError(t, err)
	_, err = p.Agent().Run(t.Context(), sess.ID, "agent:bash:echo tea")
	require.NoError(t, err)
	result, held := p.eval(t, `return table.concat(log, "\n"), held`)
	require.Equal(t, strings.Join([]string{
		"main user", "main start", "main request", "main agent",
		"sub request", "sub bash", "sub request",
		"main assistant", "main request", "main assistant", "main end",
	}, "\n"), result)
	require.Equal(t, errHeldUp.Error(), held)
	require.Contains(t, strings.Join(p.requests(), ""), "Tool call blocked by the test plugin. Reason: not even a subagent")
}

func TestPermissionRequests(t *testing.T) {
	p := newPluginApp(t, `
		asked = {}
		crush.on("permission_request:bash", function(ev)
			asked[#asked + 1] = table.concat({ ev.tool, ev.action, ev.input.command, tostring(ev.danger ~= nil), ev.path == crush.cwd and "here" or ev.path }, "|")
			if ev.input.command:find("allowed") then ev:allow() end
			if ev.input.command:find("denied") then ev:deny("use trash") end
			if ev.input.command:find("slow") then crush.sleep(600) end
		end)`)
	id := p.open(t)
	prompts := p.Permissions.Subscribe(t.Context())
	noPrompt := func() {
		t.Helper()
		select {
		case prompt := <-prompts:
			t.Fatalf("the user was asked about %v", prompt.Payload.Params)
		default:
		}
	}

	_, err := p.Agent().Run(t.Context(), id, "bash:touch allowed")
	require.NoError(t, err)
	noPrompt()
	require.FileExists(t, filepath.Join(p.config.WorkingDir(), "allowed"))

	// The model hears whose decision it was, and goes on.
	_, err = p.Agent().Run(t.Context(), id, "bash:touch denied")
	require.NoError(t, err)
	noPrompt()
	require.NoFileExists(t, filepath.Join(p.config.WorkingDir(), "denied"))
	require.Contains(t, p.requests()[len(p.requests())-1], "Permission denied by the test plugin. Reason: use trash")
	msgs, err := p.Messages.List(t.Context(), id)
	require.NoError(t, err)
	denied := msgs[len(msgs)-2].ToolResults()[0]
	require.Equal(t, "Permission denied by the test plugin. Reason: use trash", denied.Content)
	require.Empty(t, denied.Outcome, "it was not the user")

	// Without an opinion the user decides, as always, and what they allow for
	// the session is settled.
	go func() { p.Permissions.GrantPersistent((<-prompts).Payload) }()
	for range 2 {
		_, err = p.Agent().Run(t.Context(), id, "bash:touch free")
		require.NoError(t, err)
	}
	noPrompt()
	require.FileExists(t, filepath.Join(p.config.WorkingDir(), "free"))

	result, _ := p.eval(t, `return table.concat(asked, "\n")`)
	require.Equal(t, "bash|execute|touch allowed|false|here\nbash|execute|touch denied|false|here\nbash|execute|touch free|false|here", result)

	done := make(chan error, 1)
	go func() { _, err := p.Agent().Run(context.Background(), id, "bash:mkdir slow"); done <- err }()
	require.Eventually(t, func() bool {
		result, _ := p.eval(t, `return #asked`)
		return result == 4.0
	}, 30*time.Second, 5*time.Millisecond)
	p.Agent().Cancel(id)
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the turn waits for the plugin although it was canceled")
	}
	noPrompt()
}

func TestRunWaitsForPluginPrompts(t *testing.T) {
	for name, test := range map[string]struct {
		source, prompt, want, err string
	}{
		"a prompt after each turn": {
			`rounds = 0
			crush.on("turn_end", function(ev)
				rounds = rounds + 1
				if rounds < 3 then crush.sleep(0.05) assert(crush.agent.send("round " .. rounds)) end
			end)`, "go", "re: go\n\nre: round 1\n\nre: round 2\n", "",
		},
		"one in place of the prompt": {`crush.on("prompt", function(ev) if not ev.plugin then ev:deny() assert(crush.agent.send("better")) end end)`, "go", "re: better\n", ""},
		"a denied prompt":            {`crush.on("prompt", function(ev) ev:deny("Not today.") end)`, "go", "\n", "Not today"},
		"a handled prompt":           {`crush.on("prompt", function(ev) ev:deny() end)`, "go", "\n", ""},
		"from the start": {
			`crush.on("start", function() assert(crush.agent.send("early")) end)
			crush.on("prompt", function(ev) if not ev.plugin then while not early do crush.sleep(0.005) end else early = true end end)`, "go", "", "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPluginApp(t, test.source)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			var out bytes.Buffer
			err := p.RunNonInteractive(ctx, &out, test.prompt, "", "", "", true, "", false)
			if test.err != "" {
				require.EqualError(t, err, test.err)
			} else {
				require.NoError(t, err)
			}
			if test.want == "" {
				// The two may come in either order, but in one session.
				sessions, err := p.Sessions.List(t.Context())
				require.NoError(t, err)
				require.Len(t, sessions, 1)
				chat := p.chat(t, sessions[0].ID)
				require.Contains(t, chat, "user:early")
				require.Contains(t, chat, "user:go")
				require.NotEmpty(t, strings.TrimSpace(out.String()))
				return
			}
			require.Equal(t, test.want, out.String())
		})
	}
}

func TestRunReportsAFailedPluginPrompt(t *testing.T) {
	p := newPluginApp(t, `
		crush.on("turn_end", function() if not sent then sent = true assert(crush.agent.send("no")) end end)
		crush.on("prompt", function(ev) if ev.plugin == "test" then ev:deny("that is enough") end end)`)
	err := p.RunNonInteractive(t.Context(), io.Discard, "go", "", "", "", true, "", false)
	require.EqualError(t, err, "that is enough")
}

func TestSessionEndIsHeard(t *testing.T) {
	p := newPluginApp(t, `
		crush.on("session_end", function(ev)
			local f = assert(io.open(crush.cwd .. "/end.txt", "w"))
			f:write(ev.reason, " ", #crush.session.messages(ev.session))
			f:close()
		end)
		crush.on("session_end", function() crush.sleep(600) end)`)
	id := p.open(t)
	_, err := p.Agent().Run(t.Context(), id, "hi")
	require.NoError(t, err)
	start := time.Now()
	p.fireSessionEnd()
	require.Less(t, time.Since(start), 30*time.Second)
	data, err := os.ReadFile(filepath.Join(p.config.WorkingDir(), "end.txt"))
	require.NoError(t, err)
	require.Equal(t, "exit 2", string(data))

	p.closing.Store(true)
	result, why := p.eval(t, `return crush.agent.send("one more")`)
	require.Equal(t, []any{"nil", errClosing.Error()}, []any{result, why})
}
