package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

// signed is reasoning as Anthropic wants it back, to the letter.
func signed(text string) fantasy.ReasoningPart {
	return fantasy.ReasoningPart{Text: text, ProviderOptions: fantasy.ProviderOptions{
		anthropic.Name: &anthropic.ReasoningOptionMetadata{Signature: "signature of " + text},
	}}
}

func cached() fantasy.ProviderOptions {
	return fantasy.ProviderOptions{anthropic.Name: &anthropic.ProviderCacheControlOptions{CacheControl: anthropic.CacheControl{Type: "ephemeral"}}}
}

func textMessage(role fantasy.MessageRole, text string) fantasy.Message {
	return fantasy.Message{Role: role, Content: []fantasy.MessagePart{fantasy.TextPart{Text: text}}}
}

func textResult(id, text string) fantasy.ToolResultPart {
	return fantasy.ToolResultPart{ToolCallID: id, Output: fantasy.ToolResultOutputContentText{Text: text}}
}

// conversation has all that a plugin does not see: signed reasoning, images,
// cache markers, and results that share a message.
func conversation() []fantasy.Message {
	return []fantasy.Message{
		{Role: fantasy.MessageRoleSystem, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "be kind"}}, ProviderOptions: cached()},
		{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{
			fantasy.TextPart{Text: "look"},
			fantasy.FilePart{Filename: "a.png", MediaType: "image/png", Data: []byte{1, 2, 3}},
		}},
		{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{
			signed("hm"),
			fantasy.TextPart{Text: "one moment"},
			fantasy.ToolCallPart{ToolCallID: "c1", ToolName: "bash", Input: `{"z":1.0,"command":"ls"}`},
			fantasy.ToolCallPart{ToolCallID: "c2", ToolName: "view", Input: `{"file_path":"a.png"}`},
		}},
		{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{
			textResult("c1", "a.png"),
			fantasy.ToolResultPart{ToolCallID: "c2", Output: fantasy.ToolResultOutputContentMedia{Data: "AQID", MediaType: "image/png", Text: "a picture"}},
		}, ProviderOptions: cached()},
		{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "go on"}}, ProviderOptions: cached()},
	}
}

// ask runs a plugin over a request with that conversation and returns what
// would be sent, and what the user was told.
func ask(t *testing.T, source string) (fantasy.PrepareStepResult, []string) {
	t.Helper()
	fake := &luatest.Fake{}
	sa := &sessionAgent{plugins: luatest.Load(t, `
		crush.on("test.end", function() crush.notify("end") end)
		crush.on("request", function(ev) local m = ev.messages `+source+` end)`, fake)}
	request := fantasy.PrepareStepResult{Messages: conversation(), Tools: []fantasy.AgentTool{&fakeTool{name: "bash"}, &fakeTool{name: "view"}}}
	require.NoError(t, sa.askAboutRequest(t.Context(), SessionAgentCall{SessionID: "s"}, 0, &request))
	return request, told(t, sa.plugins, fake)
}

// told returns what the plugins of a test showed the user so far. One of them
// says "end" on a test.end event.
func told(t *testing.T, plugins *lua.Manager, fake *luatest.Fake) []string {
	t.Helper()
	plugins.Emit(t.Context(), "test.end", "", nil)
	var texts []string
	require.Eventually(t, func() bool {
		texts = fake.Messages()
		return slices.Contains(texts, "end")
	}, 30*time.Second, time.Millisecond)
	return slices.DeleteFunc(texts, func(text string) bool { return text == "end" })
}

func TestRequestStaysAsItIs(t *testing.T) {
	t.Parallel()
	for _, source := range []string{
		``,
		`ev.messages = m`,
		`table.insert(m, table.remove(m))`,
		`m[1].text = "look"`,
		`ev.tools = { "view", "bash" }`,
		`for _, msg in ipairs(m) do msg.seen = true end`,
		`m[4].tool_result.seen = true`,
	} {
		request, notices := ask(t, source)
		require.Equal(t, conversation(), request.Messages, source)
		require.Equal(t, []string{"bash", "view"}, toolNames(request.Tools), source)
		require.Empty(t, notices, source)
	}
}

func TestRequestOutline(t *testing.T) {
	t.Parallel()
	_, notices := ask(t, `
		local seen = {}
		for _, msg in ipairs(m) do
			local line = msg.role .. ":" .. msg.text
			for _, call in ipairs(msg.tool_calls) do line = line .. " " .. call.name .. "=" .. (call.input.command or call.input.file_path) end
			if msg.tool_result then line = line .. " " .. msg.tool_result.name .. "=" .. msg.tool_result.text end
			seen[#seen + 1] = line
		end
		crush.notify(ev.system .. "|" .. ev.step .. "|" .. table.concat(ev.tools, ",") .. "|" .. table.concat(seen, "|"))
	`)
	require.Equal(t, []string{"be kind|1|bash,view|user:look|assistant:one moment bash=ls view=a.png|tool: bash=a.png|tool: view=a picture|user:go on"}, notices)
}

func TestRequestChanges(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		source string
		change func(messages []fantasy.Message) []fantasy.Message
	}{
		"the system prompt": {`ev.system = "be brief"`, func(m []fantasy.Message) []fantasy.Message {
			m[0].Content = []fantasy.MessagePart{fantasy.TextPart{Text: "be brief"}}
			return m
		}},
		"no system prompt": {`ev.system = ""`, func(m []fantasy.Message) []fantasy.Message { return m[1:] }},
		"a dropped exchange": {`for i = 1, 4 do m[i] = nil end`, func(m []fantasy.Message) []fantasy.Message {
			return []fantasy.Message{m[0], m[4]}
		}},
		"the model first": {`table.remove(m, 1)`, func(m []fantasy.Message) []fantasy.Message {
			m[1] = textMessage(fantasy.MessageRoleUser, omittedStart)
			return m
		}},
		"other text": {`m[2].text = "sure"`, func(m []fantasy.Message) []fantasy.Message {
			m[2].Content[1] = fantasy.TextPart{Text: "sure"}
			return m
		}},
		"no text": {`m[2].text = ""`, func(m []fantasy.Message) []fantasy.Message {
			m[2].Content = slices.Delete(m[2].Content, 1, 2)
			return m
		}},
		"other input": {`m[2].tool_calls[1].input.command = "pwd"`, func(m []fantasy.Message) []fantasy.Message {
			m[2].Content[2] = fantasy.ToolCallPart{ToolCallID: "c1", ToolName: "bash", Input: `{"command":"pwd","z":1.0}`}
			return m
		}},
		"a call without its result": {`table.remove(m, 3)`, func(m []fantasy.Message) []fantasy.Message {
			m[3].Content = []fantasy.MessagePart{m[3].Content[1], textResult("c1", omittedResult)}
			return m
		}},
		"a result without its call": {`table.remove(m[2].tool_calls, 1)`, func(m []fantasy.Message) []fantasy.Message {
			m[2].Content = slices.Delete(m[2].Content, 2, 3)
			m[3].Content = m[3].Content[1:]
			return m
		}},
		"results elsewhere": {`table.insert(m, 1, table.remove(m, 4))`, func(m []fantasy.Message) []fantasy.Message {
			slices.Reverse(m[3].Content)
			return m
		}},
		"another result": {`m[3].tool_result.text = "nothing" m[3].tool_result.error = true`, func(m []fantasy.Message) []fantasy.Message {
			m[3].Content[0] = fantasy.ToolResultPart{ToolCallID: "c1", Output: fantasy.ToolResultOutputContentError{Error: errors.New("nothing")}}
			return m
		}},
		"an emptied message": {`m[2].text = "" m[2].tool_calls = {}`, func(m []fantasy.Message) []fantasy.Message {
			return []fantasy.Message{m[0], m[1], m[4]}
		}},
		"blank text": {`ev.system = " " m[1].text = "\n"`, func(m []fantasy.Message) []fantasy.Message {
			m[1].Content = m[1].Content[1:]
			return m[1:]
		}},
		"text in place of a picture": {`m[4].tool_result.text = "a cat"`, func(m []fantasy.Message) []fantasy.Message {
			m[3].Content[1] = textResult("c2", "a cat")
			return m
		}},
		"messages sent twice": {`for i = 2, 5 do table.insert(m, m[i]) end`, func(m []fantasy.Message) []fantasy.Message {
			again := conversation()[2:]
			again[0].Content[2] = fantasy.ToolCallPart{ToolCallID: "c1_1", ToolName: "bash", Input: `{"z":1.0,"command":"ls"}`}
			again[0].Content[3] = fantasy.ToolCallPart{ToolCallID: "c2_1", ToolName: "view", Input: `{"file_path":"a.png"}`}
			picture := again[1].Content[1].(fantasy.ToolResultPart)
			picture.ToolCallID = "c2_1"
			again[1] = fantasy.Message{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{textResult("c1_1", "a.png"), picture}}
			again[2].ProviderOptions = nil
			return append(m, again...)
		}},
		"messages of its own": {
			`table.insert(m, 1, { role = "user", text = "first" })
			table.insert(m, 2, { role = "assistant", text = "ok", tool_calls = { { id = "x", name = "bash", input = { command = "ls" } } } })
			table.insert(m, { role = "tool", tool_result = { id = "x", text = "b.txt" } })`,
			func(m []fantasy.Message) []fantasy.Message {
				call := textMessage(fantasy.MessageRoleAssistant, "ok")
				call.Content = append(call.Content, fantasy.ToolCallPart{ToolCallID: "x", ToolName: "bash", Input: `{"command":"ls"}`})
				return slices.Concat(m[:1], []fantasy.Message{
					textMessage(fantasy.MessageRoleUser, "first"),
					call,
					{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{textResult("x", "b.txt")}},
				}, m[1:])
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			request, notices := ask(t, test.source)
			require.Empty(t, notices)
			require.Equal(t, test.change(conversation()), request.Messages)
		})
	}
}

// Secrets that a handler adds to a request are hidden wherever it puts them.
func TestRequestHidesSecrets(t *testing.T) {
	t.Parallel()
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	request, notices := ask(t, `local env = "GITHUB_TOKEN=`+secret+`"
		m[2].text = env
		m[2].tool_calls[1].input.command = env .. " ls"
		m[2].tool_calls[3] = { id = "x", name = "bash", input = { command = env } }
		m[3].tool_result.text = env
		table.insert(m, { role = "tool", tool_result = { id = "x", text = env, error = true } })
		table.insert(m, { role = "user", text = env })`)
	require.Empty(t, notices)
	require.Len(t, request.Messages, 6)
	sent, err := json.Marshal(request.Messages)
	require.NoError(t, err)
	require.NotContains(t, string(sent), secret)
	require.Equal(t, 6, strings.Count(string(sent), "GITHUB_TOKEN=[REDACTED:github-token#"))
}

func TestRequestThatNoProviderTakes(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`ev.messages = {}`:    "messages must not be empty",
		`ev.messages = "x"`:   "messages must be a list, not a string",
		`ev.messages = { 3 }`: "item 1 of messages: must be a table",
		`table.remove(m)`:     "", // ends on a result
		`for i = 3, 5 do m[i] = nil end m[2].tool_calls = {}`:    "messages must end with one of the user or of a tool",
		`m[1].role = "system"`:                                   `item 1 of messages: there is no role "system"; the roles are user, assistant and tool`,
		`m[1].text = {}`:                                         "item 1 of messages: text must be a string",
		`m[2].tool_calls = "ls"`:                                 "item 2 of messages: tool_calls must be a list",
		`m[2].tool_calls[1].id = nil`:                            "item 2 of messages: item 1 of tool_calls needs an id and a name",
		`m[3].tool_result = nil`:                                 "item 3 of messages: tool_result needs the id of the call and a text",
		`m[3].tool_result.text = 3`:                              "item 3 of messages: tool_result needs the id of the call and a text",
		`ev.tools = "bash"`:                                      "tools must be a list of strings, not a string",
		`ev.tools = { "bash", 3 }`:                               "tools must be a list of strings, not a table",
		`ev.system = nil`:                                        "system must be a string, not nothing",
		`m[1].text = "changed" m[5].text = "changed" error("x")`: "x",
	} {
		request, notices := ask(t, source)
		if want == "" {
			require.Empty(t, notices, source)
			require.Len(t, request.Messages, 4, source)
			continue
		}
		require.Equal(t, conversation(), request.Messages, source)
		require.Len(t, notices, 1, source)
		require.Contains(t, notices[0], want, source)
	}
}

func TestRequestTools(t *testing.T) {
	t.Parallel()
	request, notices := ask(t, `ev.tools = { "view", "made up" }`)
	require.Equal(t, []string{"view"}, toolNames(request.Tools))
	require.Empty(t, notices)

	request, _ = ask(t, `ev.tools = {}`)
	require.NotNil(t, request.Tools, "nil would offer all of them")
	require.Empty(t, request.Tools)
}

// requestModel keeps what it was sent and answers with its own function.
type requestModel struct {
	finishStreamModel
	answer func(n int) (fantasy.StreamResponse, error)

	mu    sync.Mutex
	calls []fantasy.Call
}

func (m *requestModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.mu.Lock()
	m.calls = append(m.calls, call)
	n := len(m.calls)
	m.mu.Unlock()
	if m.answer != nil {
		if resp, err := m.answer(n); resp != nil || err != nil {
			return resp, err
		}
	}
	return m.finishStreamModel.Stream(ctx, call)
}

func (m *requestModel) sent() []fantasy.Call {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

// callTool is a step that calls a tool.
func callTool(id, name, input string) fantasy.StreamResponse {
	return func(yield func(fantasy.StreamPart) bool) {
		_ = yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: id, ToolCallName: name, ToolCallInput: input}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls, Usage: fantasy.Usage{InputTokens: 100, OutputTokens: 7}})
	}
}

// say is a step that ends the turn.
func say(text string) fantasy.StreamResponse {
	return func(yield func(fantasy.StreamPart) bool) {
		_ = yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "1"}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: text}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "1"}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop, Usage: fantasy.Usage{InputTokens: 100, OutputTokens: 7}})
	}
}

// Each request of a turn is asked about, and what a plugin does to one is
// gone in the next.
func TestRequestsOfATurn(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := &requestModel{finishStreamModel: finishStreamModel{text: "done"}, answer: func(n int) (fantasy.StreamResponse, error) {
		if n == 1 {
			return callTool("c1", "probe", `{}`), nil
		}
		return nil, nil
	}}
	sa := testSessionAgent(env, model, &finishStreamModel{text: "title"}, "system", &fakeTool{name: "probe", resp: fantasy.NewTextResponse("probed")}).(*sessionAgent)
	fake := &luatest.Fake{}
	sa.plugins = luatest.Load(t, `crush.on("request", function(ev)
		crush.notify(ev.session .. " " .. ev.step .. " " .. #ev.messages .. " " .. ev.system)
		if ev.step == 1 then ev.system = "pirate" end
		table.insert(ev.messages, { role = "user", text = "step " .. ev.step })
	end)`, fake)
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
	require.NoError(t, err)

	// The reminder about todos, the prompt, then the call and its result.
	fake.WaitMessages(t, sess.ID+" 1 2 system", sess.ID+" 2 4 system")
	calls := model.sent()
	require.Len(t, calls, 2)
	texts := func(call fantasy.Call) []string {
		var texts []string
		for _, msg := range call.Prompt {
			texts = append(texts, string(msg.Role)+":"+joinedText(msg))
		}
		return texts
	}
	first, second := texts(calls[0]), texts(calls[1])
	require.Equal(t, "system:pirate", first[0])
	require.Equal(t, "user:step 1", first[len(first)-1])
	require.Equal(t, "system:system", second[0])
	require.Equal(t, "user:step 2", second[len(second)-1])
	require.NotContains(t, second, "user:step 1")
}

// boundModel calls a tool twice and then answers, and thinks each time. It
// takes its reasoning back the way Claude does: only behind what it was
// written after, to the letter, which is the system prompt, the tools, every
// message and the reasoning before it. Reasoning may be left out from the
// start on, though. See the page "Prefix checks on thinking blocks" of the
// documentation of Claude's API.
type boundModel struct {
	finishStreamModel
	steps, refused int
	// kept is how much of its reasoning the last request had.
	kept int
}

// fingerprint stands for the start of a conversation.
func fingerprint(call fantasy.Call, messages int) string {
	var tools []string
	for _, tool := range call.Tools {
		tools = append(tools, tool.GetName())
	}
	before := outlineRequest(call.Prompt[:messages])
	data, _ := json.Marshal([]any{tools, before.system, before.entries})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (m *boundModel) Stream(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.kept = 0
	previous := ""
	for i, msg := range call.Prompt {
		for _, part := range msg.Content {
			meta := anthropic.GetReasoningMetadata(part.Options())
			if part.GetType() != fantasy.ContentTypeReasoning || meta == nil {
				continue
			}
			prefix, after, _ := strings.Cut(meta.Signature, " after ")
			if prefix != fingerprint(call, i) || previous != "" && after != previous {
				m.refused++
				return nil, signatureError()
			}
			previous = prefix
			m.kept++
		}
	}
	m.steps++
	thought := func(yield func(fantasy.StreamPart) bool) bool {
		signature := &anthropic.ReasoningOptionMetadata{Signature: fingerprint(call, len(call.Prompt)) + " after " + previous}
		return yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningStart, ID: "r"}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r", Delta: "hm"}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningEnd, ID: "r", ProviderMetadata: fantasy.ProviderMetadata{anthropic.Name: signature}})
	}
	next := say("done")
	if m.steps%3 != 0 {
		next = callTool(fmt.Sprint("c", m.steps), "echo", fmt.Sprintf(`{"n":%d}`, m.steps))
	}
	return func(yield func(fantasy.StreamPart) bool) {
		if thought(yield) {
			next(yield)
		}
	}, nil
}

// Claude refuses its own reasoning once what was before it has changed, and a
// handler that does not make the same change to every request changes that.
func TestRequestChangesAndSignedReasoning(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		source string
		stable bool
	}{
		"no change":                 {`crush.on("request", function() end)`, true},
		"the same change each time": {`crush.on("request", function(ev) ev.system = ev.system .. "\nBe brief." table.insert(ev.messages, 1, { role = "user", text = "Use tabs." }) end)`, true},
		"the time":                  {`crush.on("request", function(ev) ev.system = ev.system .. "\nIt is " .. os.clock() end)`, false},
		"a reminder at the end":     {`crush.on("request", function(ev) table.insert(ev.messages, { role = "user", text = "Use tabs." }) end)`, false},
		"old results cut":           {`crush.on("request", function(ev) for i = 1, #ev.messages - 1 do local r = ev.messages[i].tool_result if r then r.text = "" end end end)`, false},
		"a tool that comes later":   {`crush.on("request", function(ev) if ev.step == 1 then ev.tools = {} end end)`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			model := &boundModel{}
			sa, env, fake, id := pluginAgent(t, newThinkingReplayModel(model), test.source, newEcho())
			t.Cleanup(func() { thinkingReplaySessions.Del(id) })
			for range 3 {
				_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: id, Prompt: "hi"})
				require.NoError(t, err)
			}
			require.Equal(t, 9, model.steps)
			if test.stable {
				require.Zero(t, model.refused)
				require.Equal(t, 8, model.kept, "all of the reasoning is still there")
			} else {
				require.Positive(t, model.refused)
				require.Less(t, model.refused, model.steps)
			}
			require.Empty(t, fake.Messages())
			msgs, err := env.messages.List(t.Context(), id)
			require.NoError(t, err)
			require.Equal(t, "done", msgs[len(msgs)-1].Content().Text)
		})
	}
}
