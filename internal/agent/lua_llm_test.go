package agent

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/stretchr/testify/require"
)

// askingPlugin puts what crush.llm returns into the event.
const askingPlugin = `crush.on("ask.it", function(ev)
	local seen = {}
	local on_text = ev.stream and function(chunk) seen[#seen + 1] = chunk end or nil
	ev.text, ev.failure = crush.llm(ev.prompt or "hi", {
		model = ev.model, session = ev.session, system = ev.system,
		max_tokens = ev.max_tokens, temperature = ev.temperature, on_text = on_text,
	})
	ev.seen = table.concat(seen, "|")
end)`

func TestAskModel(t *testing.T) {
	t.Parallel()
	server := newChatServer(t, echoModel)
	coord, env := newLuaCoordinator(t, server, askingPlugin)
	changeModel(t, coord, "mock", func(_ *config.ProviderConfig, m *catwalk.Model) { m.Pricing = catwalk.Pricing{Input: 1, Output: 10} })
	changeModel(t, coord, "other", func(p *config.ProviderConfig, m *catwalk.Model) {
		m.Pricing = catwalk.Pricing{Input: 1, Output: 10}
		m.Reasoning = catwalk.Reasoning{Thinking: catwalk.ThinkingAlways}
		m.DefaultMaxTokens = 9000
		p.FlatRate = true
		p.SystemPromptPrefix = "The prefix."
	})
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	plugins := coord.cfg.Plugins()
	ask := func(ev lua.Event) lua.Event {
		t.Helper()
		return plugins.Emit(t.Context(), "ask.it", "", ev)
	}
	cost := func() float64 {
		t.Helper()
		sess, err := env.sessions.Get(t.Context(), sess.ID)
		require.NoError(t, err)
		return sess.Cost
	}

	// Without a session nobody pays.
	require.Equal(t, "from mock-model", ask(lua.Event{})["text"])
	require.Zero(t, cost())
	last := func() chatRequest { return server.all()[len(server.all())-1] }
	require.Equal(t, int64(1), last().body.Get("messages.#").Int())
	require.Equal(t, "hi", last().get("messages.0.content"))
	require.Equal(t, "128", last().get("max_tokens"))
	require.False(t, last().body.Get("tools").Exists())

	// The one the user is in, unless the plugin names another.
	plugins.SetSession("nowhere")
	const price = (1000*1 + 100*10) / 1e6
	require.Equal(t, "from mock-model", ask(lua.Event{"session": sess.ID})["text"])
	require.InDelta(t, price, cost(), 1e-12)
	plugins.SetSession(sess.ID)
	ev := ask(lua.Event{"stream": true, "system": "Be brief.", "max_tokens": 5, "temperature": 0.5})
	require.Equal(t, "from mock-model", ev["seen"])
	require.InDelta(t, 2*price, cost(), 1e-12)
	require.Equal(t, "Be brief.", last().get("messages.0.content"))
	require.Equal(t, "5", last().get("max_tokens"))
	require.Equal(t, "0.5", last().get("temperature"))

	require.Equal(t, "from mock-reasoner", ask(lua.Event{"model": "large"})["text"])
	before := cost()
	require.Equal(t, "from other-model", ask(lua.Event{"model": "other/other-model", "system": "Be brief.", "max_tokens": 5})["text"])
	require.Equal(t, before, cost(), "a flat rate covers it")
	require.Equal(t, "4096", last().get("max_tokens"), "a model that thinks would not get to its reply with less")
	require.Equal(t, "The prefix.", last().get("messages.0.content"))
	require.Equal(t, "Be brief.", last().get("messages.1.content"))

	// A session's own models come first.
	require.NoError(t, coord.SetSessionSmallModel(t.Context(), sess.ID, config.SelectedModel{Provider: "other", Model: "other-model"}))
	require.Equal(t, "from other-model", ask(lua.Event{"model": "small"})["text"])

	for _, tt := range []struct {
		ev   lua.Event
		want string
	}{
		{lua.Event{"model": "nobody/m"}, `provider "nobody" is not available; use one of: mock, other`},
		{lua.Event{"model": "mock/m"}, `model "m" is not available from provider "mock"; use one of: mock-model, mock-reasoner`},
		{lua.Event{"prompt": " "}, "prompt is empty"},
	} {
		ev := ask(tt.ev)
		require.Nil(t, ev["text"])
		require.Equal(t, tt.want, ev["failure"])
	}
}

// A plugin may have a model sum up a file or what a tool printed.
func TestAskModelHidesSecrets(t *testing.T) {
	t.Parallel()
	server := newChatServer(t, echoModel)
	coord, _ := newLuaCoordinator(t, server, askingPlugin)
	env := "GITHUB_TOKEN=ghp_" + strings.Repeat("a1B2", 9)
	for _, hidden := range []bool{true, false} {
		coord.cfg.Config().Options.RedactSecrets = &hidden
		ev := coord.cfg.Plugins().Emit(t.Context(), "ask.it", "", lua.Event{"system": env, "prompt": "Sum this up:\n" + env})
		require.Equal(t, "from mock-model", ev["text"])
		request := server.all()[len(server.all())-1]
		for i, before := range []string{"", "Sum this up:\n"} {
			got := request.get(fmt.Sprintf("messages.%d.content", i))
			if hidden {
				require.Regexp(t, "^"+before+`GITHUB_TOKEN=\[REDACTED:github-token#[0-9a-f]+\]$`, got)
			} else {
				require.Equal(t, before+env, got)
			}
		}
	}
}

func TestAskModelFailures(t *testing.T) {
	t.Parallel()
	server := newChatServer(t, func(r chatRequest) chatReply {
		switch r.get("messages.0.content") {
		case "refused":
			return chatReply{status: http.StatusBadRequest, text: "no such thing"}
		case "unsafe":
			return chatReply{finish: "content_filter"}
		case "long":
			return chatReply{finish: "length"}
		case "cut":
			return chatReply{text: "half a ", cut: true}
		}
		return chatReply{}
	})
	coord, _ := newLuaCoordinator(t, server, askingPlugin)
	ask := func(prompt string) lua.Event {
		return coord.cfg.Plugins().Emit(t.Context(), "ask.it", "", lua.Event{"prompt": prompt, "stream": true})
	}
	require.Equal(t, "Bad Request: no such thing", ask("refused")["failure"])
	require.Equal(t, "the model replied without any text", ask("empty")["failure"])
	require.Equal(t, "Refused: "+refusalMessage, ask("unsafe")["failure"])
	require.Equal(t, "the model used up max_tokens before it wrote any text; allow it more", ask("long")["failure"])

	// The plugin has seen half of the text, so it can't start over.
	ev := ask("cut")
	require.Equal(t, "half a ", ev["seen"])
	require.Contains(t, ev["failure"], "EOF")
	require.Len(t, server.all(), 5)
}

// The session a tool call or a routed request belongs to pays for what the
// plugin asks meanwhile, whichever one the user looks at.
func TestAskModelBillsTheSessionItRunsFor(t *testing.T) {
	t.Parallel()
	server := newChatServer(t, echoModel)
	coord, env := newLuaCoordinator(t, server, `crush.provider("judge", {
		models = { { id = "auto" } },
		route = function(request)
			assert(crush.llm("Is it hard?") == "from mock-model")
			return "other/other-model"
		end,
	})`)
	changeModel(t, coord, "mock", func(_ *config.ProviderConfig, m *catwalk.Model) { m.Pricing = catwalk.Pricing{Input: 1} })
	coord.cfg.Plugins().SetSession("elsewhere")
	sessionID, msgs, err := runOn(t, coord, env, "judge/auto", "hi")
	require.NoError(t, err)
	require.Equal(t, "from other-model", msgs[len(msgs)-1].Content().Text)
	require.Equal(t, []string{"mock-model", "other-model"}, server.models())
	sess, err := env.sessions.Get(t.Context(), sessionID)
	require.NoError(t, err)
	require.InDelta(t, 0.001, sess.Cost, 1e-12)
}

func TestAskModelOfAPlugin(t *testing.T) {
	t.Parallel()
	coord, _ := newLuaCoordinator(t, newChatServer(t, echoModel), askingPlugin, `
		crush.provider("echo", {
			models = { { id = "m" }, { id = "loop" } },
			run = function(request)
				if request.model == "loop" then return crush.llm("again", { model = "echo/loop" }) end
				return "you said " .. request.messages[1].text
			end,
		})`)
	ask := func(model string) lua.Event {
		return coord.cfg.Plugins().Emit(t.Context(), "ask.it", "", lua.Event{"model": model})
	}
	require.Equal(t, "you said hi", ask("echo/m")["text"])
	require.Contains(t, ask("echo/loop")["failure"], "Answering a request to echo/loop took another request to it")
}
