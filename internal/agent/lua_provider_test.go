package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// chatServer is an OpenAI-compatible server that keeps the requests it gets,
// apart from those for titles.
type chatServer struct {
	url string

	mu       sync.Mutex
	requests []chatRequest
}

type chatRequest struct {
	header http.Header
	body   gjson.Result
}

func (r chatRequest) get(path string) string { return r.body.Get(path).String() }

// chatReply is what a chatServer answers: an error if status is set, else
// text, for which it reports 1000 tokens in and 100 out.
type chatReply struct {
	status int
	text   string
	finish string // the reason it ends, "stop" if empty
	// cut ends the connection after the text, before the reply is complete.
	cut bool
}

func newChatServer(t *testing.T, answer func(r chatRequest) chatReply) *chatServer {
	t.Helper()
	s := &chatServer{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		request := chatRequest{header: r.Header, body: gjson.ParseBytes(data)}
		reply := chatReply{text: "Some title"}
		if !strings.Contains(string(data), "Generate a concise title") {
			s.mu.Lock()
			s.requests = append(s.requests, request)
			s.mu.Unlock()
			reply = answer(request)
		}
		if reply.status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(reply.status)
			fmt.Fprintf(w, `{"error":{"message":%q}}`, reply.text)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Ratelimit-Remaining", "7")
		const chunk = `{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":%s,"finish_reason":%s}],"usage":%s}`
		text, _ := json.Marshal(reply.text)
		fmt.Fprintf(w, "data: "+chunk+"\n\n", `{"role":"assistant","content":`+string(text)+`}`, "null", "null")
		if reply.cut {
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		finish := `"` + cmp.Or(reply.finish, "stop") + `"`
		fmt.Fprintf(w, "data: "+chunk+"\n\ndata: [DONE]\n\n", `{}`, finish, `{"prompt_tokens":1000,"completion_tokens":100,"total_tokens":1100}`)
	}))
	t.Cleanup(server.Close)
	s.url = server.URL
	return s
}

// models are the models that were asked so far.
func (s *chatServer) models() []string {
	var models []string
	for _, r := range s.all() {
		models = append(models, r.get("model"))
	}
	return models
}

func (s *chatServer) all() []chatRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

// echoModel answers with the model that was asked.
func echoModel(r chatRequest) chatReply { return chatReply{text: "from " + r.get("model")} }

// newLuaCoordinator returns a coordinator with running plugins, whose other
// models are served by server.
func newLuaCoordinator(t *testing.T, server *chatServer, plugins ...string) (*coordinator, fakeEnv) {
	t.Helper()
	coord, env := newProviderCoordinator(t, server.url, plugins...)
	coord.dispatched = csync.NewMap[string, *dispatchedAgent]()
	manager := coord.cfg.Plugins()
	for _, p := range manager.Plugins() {
		require.NoError(t, p.Err)
	}
	manager.AttachHost(askHost{coord})
	manager.Start()
	t.Cleanup(manager.Close)
	return coord, env
}

// askHost answers crush.llm.
type askHost struct{ c *coordinator }

func (h askHost) Do(ctx context.Context, request any) (any, error) {
	if llm, ok := request.(lua.LLM); ok {
		return h.c.AskModel(ctx, llm)
	}
	return nil, fmt.Errorf("unexpected %T", request)
}

// runOn runs a prompt in a new session on "provider/model" and returns the
// messages of the session.
func runOn(t *testing.T, c *coordinator, env fakeEnv, model, prompt string, attachments ...message.Attachment) (sessionID string, msgs []message.Message, err error) {
	t.Helper()
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	providerID, modelID, _ := strings.Cut(model, "/")
	require.NoError(t, c.SetSessionModel(t.Context(), sess.ID, config.SelectedModel{Provider: providerID, Model: modelID}))
	_, err = c.run(t.Context(), nil, nil, sess.ID, prompt, attachments...)
	msgs, listErr := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, listErr)
	return sess.ID, msgs, err
}

// changeModel changes a model of the config and its provider.
func changeModel(t *testing.T, c *coordinator, provider string, change func(p *config.ProviderConfig, m *catwalk.Model)) {
	t.Helper()
	pc, ok := c.cfg.Config().Providers.Get(provider)
	require.True(t, ok)
	pc.Models = append([]catwalk.Model(nil), pc.Models...)
	change(&pc, &pc.Models[0])
	c.cfg.Config().Providers.Set(provider, pc)
	require.NoError(t, c.rebuildModels(t.Context()))
}

func TestLuaProviderRunsATurn(t *testing.T) {
	t.Parallel()
	coord, env := newLuaCoordinator(t, newChatServer(t, echoModel), `
		local go = false
		crush.on("echo.go", function() go = true end)
		crush.provider("echo", {
			name = "Echo",
			models = { { id = "echo-1", name = "Echo 1", cost = { input = 10, output = 100 } } },
			run = function(request, reply)
				local last = request.messages[#request.messages]
				if last.role == "tool" then
					reply:usage { input = 2000, output = 10, cached = 1000 }
					return "It says" .. last.tool_result.text:match(": %w+")
				end
				assert(last.text == "read the note" and request.session and request.system:find("Crush") and #request.tools > 5)
				reply:thinking("Let me look.")
				reply:text("One ")
				while not go do crush.sleep(0.001) end
				reply:text("moment.")
				reply:tool("view", { file_path = "note.txt" })
				reply:usage { input = 1000, output = 100, cost = 0.5 }
			end,
		})`)
	require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "note.txt"), []byte("note: buy milk"), 0o644))

	// The text must be there while the plugin is still writing.
	updates := env.messages.Subscribe(t.Context())
	go func() {
		for update := range updates {
			if update.Payload.Content().Text == "One " {
				coord.cfg.Plugins().Emit(context.Background(), "echo.go", "", lua.Event{})
				return
			}
		}
	}()
	sessionID, msgs, err := runOn(t, coord, env, "echo/echo-1", "read the note")
	require.NoError(t, err)

	require.Len(t, msgs, 4)
	first, result, second := msgs[1], msgs[2], msgs[3]
	require.Equal(t, "echo", first.Provider)
	require.Equal(t, "Echo 1", first.ModelName)
	require.Equal(t, "Let me look.", first.ReasoningContent().Thinking)
	require.Equal(t, "One moment.", first.Content().Text)
	require.Len(t, first.ToolCalls(), 1)
	require.Equal(t, "view", first.ToolCalls()[0].Name)
	require.JSONEq(t, `{"file_path":"note.txt"}`, first.ToolCalls()[0].Input)
	require.False(t, result.ToolResults()[0].IsError, result.ToolResults()[0].Content)
	require.Equal(t, "It says: buy", second.Content().Text)
	require.Equal(t, message.FinishReasonEndTurn, second.FinishReason())
	require.Empty(t, second.PrismModelName, "a provider that answers itself has nobody else to name")

	sess, err := env.sessions.Get(t.Context(), sessionID)
	require.NoError(t, err)
	// What the plugin says for the first reply, and the prices for the second.
	require.InDelta(t, 0.5+(1000*10+1000*10+10*100)/1e6, sess.Cost, 1e-9)
}

func TestLuaProviderFailures(t *testing.T) {
	t.Parallel()
	coord, env := newLuaCoordinator(t, newChatServer(t, echoModel), `
		local asked = 0
		crush.on("count.asked", function(ev) ev.asked = asked end)
		crush.provider("bad", {
			models = { { id = "says" }, { id = "bug" } },
			run = function(request, reply)
				if #request.tools == 0 then return "title" end
				asked = asked + 1
				reply:text("Half a ")
				if request.model == "says" then return nil, "you are out of credits" end
				local t = nil
				return t.x
			end,
		})`)
	for model, want := range map[string]string{
		"bad/says": "you are out of credits",
		"bad/bug":  "plugin1.lua:12: attempt to index a non-table object(nil) with key 'x'",
	} {
		_, msgs, err := runOn(t, coord, env, model, "hi")
		require.Error(t, err)
		last := msgs[len(msgs)-1]
		require.Equal(t, message.FinishReasonError, last.FinishReason())
		require.Equal(t, "Plugin Plugin1 Failed", last.FinishPart().Message)
		require.Equal(t, want, last.FinishPart().Details)
		require.Equal(t, "Half a ", last.Content().Text)
	}
	require.Equal(t, 2.0, coord.cfg.Plugins().Emit(t.Context(), "count.asked", "", lua.Event{})["asked"], "a failure is not tried again by itself")
}

func TestLuaProviderDecidesWhatToRetry(t *testing.T) {
	t.Parallel()
	coord, _ := newLuaCoordinator(t, newChatServer(t, echoModel), `
		crush.provider("busy", {
			models = { { id = "retry" }, { id = "never" } },
			run = function(request)
				-- Fantasy takes such words for a lost connection.
				return nil, { message = "connection error: refused", retry = request.model == "retry" }
			end,
		})`)
	for model, retry := range map[string]bool{"retry": true, "never": false} {
		m, err := coord.selectionModel(config.SelectedModel{Provider: "busy", Model: model}, false)
		require.NoError(t, err)
		_, err = m.Model.Generate(t.Context(), fantasy.Call{})
		failed, ok := errors.AsType[*fantasy.ProviderError](err)
		require.True(t, ok, "%v", err)
		require.Equal(t, retry, failed.IsRetryable())
	}
}

func TestEscapeStopsALuaProvider(t *testing.T) {
	t.Parallel()
	// Lua's own library knows nothing of cancellation, and this search tries
	// a hundred million ways to match.
	stuck := `function() ("a"):rep(27):find(("a?"):rep(27) .. ("a"):rep(27)) end`
	for name, provider := range map[string]string{
		"that waits":           `run = function() crush.sleep(60) end`,
		"that is stuck":        `run = ` + stuck,
		"with a route like it": `route = ` + stuck,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			coord, env := newLuaCoordinator(t, newChatServer(t, echoModel), `crush.provider("slow", { models = { { id = "m" } }, `+provider+` })`)
			updates := env.messages.Subscribe(t.Context())
			go func() {
				for update := range updates {
					if update.Payload.Role == message.Assistant {
						// Let it get to where it waits.
						time.Sleep(50 * time.Millisecond)
						coord.Cancel(update.Payload.SessionID)
						return
					}
				}
			}()
			start := time.Now()
			_, msgs, err := runOn(t, coord, env, "slow/m", "hi")
			require.ErrorIs(t, err, context.Canceled)
			require.Less(t, time.Since(start), 8*time.Second)
			require.Equal(t, message.FinishReasonCanceled, msgs[len(msgs)-1].FinishReason())
		})
	}
}

// Chunks of bytes from a pipe or a socket can end within a character.
func TestLuaReplyJoinsSplitCharacters(t *testing.T) {
	t.Parallel()
	coord, _ := newLuaCoordinator(t, newChatServer(t, echoModel), `
		crush.provider("bytes", { models = { { id = "m" } }, run = function(request, reply)
			for byte in ("né 🎉!"):gmatch(".") do reply:text(byte) end
			reply:text("\240\159")
			reply:thinking("a\255b")
			reply:text("")
			reply:text("end")
		end })`)
	m, err := coord.selectionModel(config.SelectedModel{Provider: "bytes", Model: "m"}, false)
	require.NoError(t, err)
	stream, err := m.Model.Stream(t.Context(), fantasy.Call{})
	require.NoError(t, err)
	var log []string
	for part := range stream {
		log = append(log, strings.TrimSpace(string(part.Type)+" "+part.ID+" "+part.Delta))
	}
	require.Equal(t, []string{
		"text_start 1", "text_delta 1 n", "text_delta 1 é", "text_delta 1", "text_delta 1 🎉", "text_delta 1 !", "text_delta 1 \uFFFD", "text_end 1",
		"reasoning_start 2", "reasoning_delta 2 a\uFFFDb", "reasoning_end 2",
		"text_start 3", "text_delta 3 end", "text_end 3",
		"finish",
	}, log)
}

func TestLuaReplyEndsWithItsRequest(t *testing.T) {
	t.Parallel()
	coord, _ := newLuaCoordinator(t, newChatServer(t, echoModel), `
		local late
		crush.on("late.error", function(ev)
			while not late do crush.sleep(0.001) end
			ev.error = late
		end)
		crush.provider("p", { models = { { id = "m" } }, run = function(request, reply)
			crush.spawn(function()
				crush.sleep(0.02)
				late = select(2, pcall(reply.text, reply, "too late"))
			end)
			return "done"
		end })`)
	m, err := coord.selectionModel(config.SelectedModel{Provider: "p", Model: "m"}, false)
	require.NoError(t, err)
	response, err := m.Model.Generate(t.Context(), fantasy.Call{})
	require.NoError(t, err)
	require.Equal(t, "done", response.Content.Text())
	ev := coord.cfg.Plugins().Emit(t.Context(), "late.error", "", lua.Event{})
	require.Contains(t, ev["error"], "the reply is over")
}

// A subagent runs on its parent's model, so on a plugin's too.
func TestSubagentOnALuaProvider(t *testing.T) {
	t.Parallel()
	coord, env := newLuaCoordinator(t, newChatServer(t, echoModel), `
		crush.provider("echo", { models = { { id = "m" } }, run = function(request, reply)
			local last = request.messages[#request.messages]
			reply:usage { input = 1, output = 1, cost = 0.25 }
			if last.role == "tool" then return "The subagent said: " .. last.tool_result.text end
			if last.text == "count" then return "three, in " .. (#request.tools > 0 and "a session with tools" or "nothing") end
			reply:tool("agent", { prompt = "count" })
		end })`)
	coord.cfg.OverridePreferredModel(config.SelectedModelTypeLarge, config.SelectedModel{Provider: "echo", Model: "m"})
	sessionID, msgs, err := runOn(t, coord, env, "echo/m", "ask a subagent")
	require.NoError(t, err)
	require.Contains(t, msgs[len(msgs)-1].Content().Text, "The subagent said: three, in a session with tools")
	sess, err := env.sessions.Get(t.Context(), sessionID)
	require.NoError(t, err)
	require.InDelta(t, 0.75, sess.Cost, 1e-9)
}

// A plugin's request reads like the calls Crush makes.
func TestLuaRequest(t *testing.T) {
	t.Parallel()
	temperature := 0.5
	request := luaRequest(t.Context(), "m", fantasy.Call{
		Prompt: fantasy.Prompt{
			fantasy.NewSystemMessage("prefix"),
			fantasy.NewSystemMessage("prompt"),
			fantasy.NewUserMessage("look", fantasy.FilePart{MediaType: "image/png", Data: []byte{1}}),
			{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{
				fantasy.ReasoningPart{Text: "hm"},
				fantasy.TextPart{Text: "I will"},
				fantasy.ToolCallPart{ToolCallID: "1", ToolName: "view", Input: `{"a":1}`},
				fantasy.ToolCallPart{ToolCallID: "2", ToolName: "bash", Input: `{"a":`},
				fantasy.ToolCallPart{ToolCallID: "3", ToolName: "shot", Input: `{}`},
			}},
			{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{
				fantasy.ToolResultPart{ToolCallID: "1", Output: fantasy.ToolResultOutputContentText{Text: "fine"}},
				fantasy.ToolResultPart{ToolCallID: "2", Output: fantasy.ToolResultOutputContentError{Error: errors.New("bad")}},
				fantasy.ToolResultPart{ToolCallID: "3", Output: fantasy.ToolResultOutputContentMedia{Text: "a shot", Data: "AQ==", MediaType: "image/png"}},
			}},
		},
		Tools: []fantasy.Tool{
			fantasy.FunctionTool{Name: "ls", Description: "Lists", InputSchema: map[string]any{"type": "object", "required": []string{}}},
			fantasy.FunctionTool{Name: "view", InputSchema: map[string]any{"required": []string{"path"}}},
		},
		MaxOutputTokens: new(int64(9)),
		Temperature:     &temperature,
		ProviderOptions: fantasy.ProviderOptions{luaName: luaOptions{effort: "low"}},
	})
	image := []lua.ModelImage{{Type: "image/png", Data: "AQ=="}}
	require.Equal(t, lua.ModelRequest{
		Model:  "m",
		System: "prefix\n\nprompt",
		Messages: []lua.ModelMessage{
			{Role: "user", Text: "look", Images: image},
			{Role: "assistant", Text: "I will", Thinking: "hm", ToolCalls: []lua.ModelToolCall{
				{ID: "1", Name: "view", Input: json.RawMessage(`{"a":1}`)},
				{ID: "2", Name: "bash", Input: json.RawMessage(`"{\"a\":"`)},
				{ID: "3", Name: "shot", Input: json.RawMessage(`{}`)},
			}},
			{Role: "tool", ToolResult: &lua.ModelToolResult{ID: "1", Text: "fine"}},
			{Role: "tool", ToolResult: &lua.ModelToolResult{ID: "2", Text: "bad", Error: true}},
			{Role: "tool", ToolResult: &lua.ModelToolResult{ID: "3", Text: "a shot"}, Images: image},
		},
		Tools: []lua.ModelTool{
			{Name: "ls", Description: "Lists", Schema: map[string]any{"type": "object", "required": []string{}}},
			{Name: "view", Schema: map[string]any{"required": []string{"path"}}},
		},
		MaxTokens:   9,
		Temperature: &temperature,
		Effort:      "low",
	}, request)
}

func TestLuaModelWithoutItsPlugin(t *testing.T) {
	t.Parallel()
	coord, env := newLuaCoordinator(t, newChatServer(t, echoModel), `
		local p = crush.provider("p", { models = { { id = "m" } }, run = function() return "hi" end })
		crush.on("p.remove", function() p.remove() end)`)
	coord.cfg.Plugins().Emit(t.Context(), "p.remove", "", lua.Event{})
	_, msgs, err := runOn(t, coord, env, "p/m", "hi")
	require.Error(t, err)
	last := msgs[len(msgs)-1].FinishPart()
	require.Equal(t, "Plugin Not Loaded", last.Message)
	require.Equal(t, `No plugin serves "p" at the moment. Load it again or choose another model.`, last.Details)
}
