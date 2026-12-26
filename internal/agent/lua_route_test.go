package agent

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
)

const routerPlugin = `crush.provider("router", {
	name = "Router",
	models = { { id = "auto", name = "Auto" }, { id = "none" }, { id = "gone" }, { id = "self" } },
	route = function(request)
		assert(request.session, "every request in this test belongs to a session")
		if request.model == "none" then return nil, "I can't decide" end
		if request.model == "gone" then return "mock/no-such-model" end
		if request.model == "self" then return "router/self" end
		local last = request.messages[#request.messages]
		if last.text and #last.text < 20 then return "mock/mock-model" end
		return "other/other-model", { effort = "high" }
	end,
})`

func TestLuaRouteSendsARequestOn(t *testing.T) {
	t.Parallel()
	server := newChatServer(t, echoModel)
	coord, env := newLuaCoordinator(t, server, routerPlugin)
	temperature := 0.25
	changeModel(t, coord, "other", func(p *config.ProviderConfig, m *catwalk.Model) {
		m.Pricing = catwalk.Pricing{Input: 3, Output: 15}
		m.Reasoning = catwalk.Reasoning{Thinking: catwalk.ThinkingToggleable, EffortLevels: catwalk.NewEffortLevels("low", "high"), DefaultEffortLevel: "low"}
		m.Options.Temperature = &temperature
		m.DefaultMaxTokens = 9000
		p.SystemPromptPrefix = "The prefix."
		p.SessionAffinityHeader = "x-pin-session"
	})

	sessionID, msgs, err := runOn(t, coord, env, "router/auto", "hi there")
	require.NoError(t, err)
	reply := msgs[len(msgs)-1]
	require.Equal(t, "from mock-model", reply.Content().Text)
	require.Equal(t, "router", reply.Provider, "the session stays on the router")
	require.Equal(t, "Auto", reply.ModelName)
	require.Equal(t, "mock/mock-model", reply.PrismModelID)
	require.Equal(t, "M", reply.PrismModelName)
	require.Empty(t, reply.PrismModelEffortName)

	_, err = coord.run(t.Context(), nil, nil, sessionID, "and now something that takes more thought")
	require.NoError(t, err)
	msgs, err = env.messages.List(t.Context(), sessionID)
	require.NoError(t, err)
	reply = msgs[len(msgs)-1]
	require.Equal(t, "from other-model", reply.Content().Text)
	require.Equal(t, "O", reply.PrismModelName)
	require.Equal(t, "High", reply.PrismModelEffortName)
	require.Equal(t, []string{"mock-model", "other-model"}, server.models())

	first, second := server.all()[0], server.all()[1]
	require.Equal(t, "128", first.get("max_tokens"), "the limit of the model that answers")
	require.False(t, first.body.Get("reasoning_effort").Exists())
	require.Equal(t, "9000", second.get("max_tokens"))
	require.Equal(t, "high", second.get("reasoning_effort"))
	require.Equal(t, "0.25", second.get("temperature"))
	require.Equal(t, "The prefix.", second.get("messages.0.content"))
	require.NotEmpty(t, second.header.Get("X-Pin-Session"))
	require.Equal(t, second.header.Get("X-Session-Id"), second.header.Get("X-Pin-Session"))
	require.Greater(t, len(second.body.Get("tools").Array()), 5)

	sess, err := env.sessions.Get(t.Context(), sessionID)
	require.NoError(t, err)
	require.InDelta(t, (1000*3+100*15)/1e6, sess.Cost, 1e-9, "by the prices of the model that answered")
}

func TestLuaRouteFailures(t *testing.T) {
	t.Parallel()
	coord, env := newLuaCoordinator(t, newChatServer(t, echoModel), routerPlugin)
	for model, want := range map[string][2]string{
		"router/none": {"Plugin Plugin1 Failed", "I can't decide"},
		"router/gone": {"Could Not Route To Mock/No-Such-Model", `model "no-such-model" is not available from provider "mock"; use one of: mock-model, mock-reasoner`},
		"router/self": {"Plugin Asked Itself", "Answering a request to router/self took another request to it, which would never end. Its plugin has to use another model there."},
	} {
		_, msgs, err := runOn(t, coord, env, model, "hi")
		require.Error(t, err)
		finish := msgs[len(msgs)-1].FinishPart()
		require.Equal(t, want, [2]string{finish.Message, finish.Details})
	}
}

func TestLuaRouteFallsBack(t *testing.T) {
	t.Parallel()
	server := newChatServer(t, echoModel)
	coord, env := newLuaCoordinator(t, server, `crush.provider("router", {
		models = { { id = "auto" } }, fallback = "other/other-model", route = function() error("oops") end,
	})`)
	_, msgs, err := runOn(t, coord, env, "router/auto", "hi")
	require.NoError(t, err)
	require.Equal(t, "from other-model", msgs[len(msgs)-1].Content().Text)
}

// A router takes images, but what it picks may not see them.
func TestLuaRouteToAModelWithoutImages(t *testing.T) {
	t.Parallel()
	server := newChatServer(t, echoModel)
	coord, env := newLuaCoordinator(t, server, routerPlugin)
	picture := message.Attachment{FileName: "a.png", FilePath: "a.png", MimeType: "image/png", Content: []byte("png")}

	_, _, err := runOn(t, coord, env, "router/auto", "what is this?", picture)
	require.NoError(t, err)
	require.NotContains(t, server.all()[0].body.Raw, "image_url")
	require.Contains(t, server.all()[0].body.Raw, "[Image/media content not supported by this model]")

	changeModel(t, coord, "mock", func(_ *config.ProviderConfig, m *catwalk.Model) { m.Capabilities.Vision = true })
	_, _, err = runOn(t, coord, env, "router/auto", "what is this?", picture)
	require.NoError(t, err)
	require.Contains(t, server.all()[1].body.Raw, "image_url")
}

// A key that ran out is renewed for a routed request as for any other.
func TestLuaRouteRefreshesCredentials(t *testing.T) {
	t.Parallel()
	server := newChatServer(t, func(r chatRequest) chatReply {
		if r.header.Get("Authorization") != "Bearer new" {
			return chatReply{status: http.StatusUnauthorized, text: "expired"}
		}
		return chatReply{text: "welcome"}
	})
	coord, env := newLuaCoordinator(t, server, routerPlugin)
	key := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(key, []byte("new"), 0o644))
	changeModel(t, coord, "mock", func(p *config.ProviderConfig, _ *catwalk.Model) {
		p.APIKey, p.APIKeyTemplate = "old", "$(cat '"+filepath.ToSlash(key)+"')"
	})
	_, msgs, err := runOn(t, coord, env, "router/auto", "hi")
	require.NoError(t, err)
	require.Equal(t, "welcome", msgs[len(msgs)-1].Content().Text)
	require.Len(t, server.all(), 2)
}

// The user has to sign in to the provider that refused, not to the router.
func TestLuaRouteAsksToSignInWhereItWasRefused(t *testing.T) {
	t.Parallel()
	coord, _ := newLuaCoordinator(t, newChatServer(t, echoModel), routerPlugin)
	notifier := &recordNotifier{}
	coord.notify = notifier
	router, err := coord.selectionModel(config.SelectedModel{Provider: "router", Model: "auto"}, false)
	require.NoError(t, err)
	picked, err := coord.selectionModel(config.SelectedModel{Provider: "other", Model: "other-model"}, false)
	require.NoError(t, err)
	picked.OAuth = true

	route := luaRoute{model: picked, provider: config.ProviderConfig{ID: "other", OAuthToken: &oauth.Token{}}}
	refused := route.mark(&fantasy.ProviderError{StatusCode: http.StatusUnauthorized, Message: "revoked"})
	require.True(t, isUnauthorized(refused))
	coord.askToSignInAgain(refused, router)
	require.Equal(t, "other", notifier.byType(notify.TypeReAuthenticate)[0].ProviderID)
	_, title, detail := turnFailure(refused, router, false)
	require.Equal(t, "Unauthorized", title)
	require.Contains(t, detail, "Please sign in to Other again")

	require.Error(t, coord.refreshRouted(t.Context(), &fantasy.ProviderError{}), "no route, so nothing to refresh")
}

func TestFitMaxTokens(t *testing.T) {
	t.Parallel()
	thinks := catwalk.Reasoning{Thinking: catwalk.ThinkingAlways}
	for name, tt := range map[string]struct {
		limit *int64
		model catwalk.Model
		want  *int64
	}{
		"no limit":                              {nil, catwalk.Model{}, nil},
		"none and 0 are the same":               {new(int64(0)), catwalk.Model{DefaultMaxTokens: 500}, new(int64(500))},
		"the caller's":                          {new(int64(40)), catwalk.Model{DefaultMaxTokens: 500}, new(int64(40))},
		"more than the model has":               {new(int64(900)), catwalk.Model{DefaultMaxTokens: 500}, new(int64(500))},
		"a title from a model that thinks":      {new(int64(40)), catwalk.Model{DefaultMaxTokens: 32000, Reasoning: thinks}, new(int64(roomToThink))},
		"the same from one with a low limit":    {new(int64(40)), catwalk.Model{DefaultMaxTokens: 500, Reasoning: thinks}, new(int64(500))},
		"keeping a cache warm needs no thought": {new(cacheWarmMaxOutputTokens), catwalk.Model{DefaultMaxTokens: 32000, Reasoning: thinks}, new(cacheWarmMaxOutputTokens)},
	} {
		require.Equal(t, tt.want, fitMaxTokens(tt.limit, Model{CatwalkCfg: tt.model}), name)
	}
	configured := Model{CatwalkCfg: catwalk.Model{DefaultMaxTokens: 500}, ModelCfg: config.SelectedModel{MaxTokens: 900}}
	require.Equal(t, int64(900), *fitMaxTokens(nil, configured), "what the user set comes before the model's own")
}

// What a router's own model costs is not known, so only the reply says it.
func TestRoutedCost(t *testing.T) {
	t.Parallel()
	coord, _ := newLuaCoordinator(t, newChatServer(t, echoModel), routerPlugin)
	usage := fantasy.Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000}
	model := Model{CatwalkCfg: catwalk.Model{Name: "Big", Pricing: catwalk.Pricing{Input: 1, Output: 2}}, ModelCfg: config.SelectedModel{Provider: "x", Model: "big"}}
	cost := func(model Model, metadata fantasy.ProviderMetadata) float64 {
		routed := coord.routedMetadata(model, fantasy.StreamPart{Usage: usage, ProviderMetadata: metadata})
		return *(&sessionAgent{}).openrouterCost(routed)
	}
	require.Equal(t, 3.0, cost(model, nil))
	require.Equal(t, 0.5, cost(model, fantasy.ProviderMetadata{luaName: luaMetadata{cost: new(0.5)}}))
	model.FlatRate = true
	require.Zero(t, cost(model, nil))

	// Of routers behind each other the last pick is the one that answered.
	inner := coord.routedMetadata(model, fantasy.StreamPart{})
	outer := coord.routedMetadata(Model{ModelCfg: config.SelectedModel{Provider: "router", Model: "auto"}}, fantasy.StreamPart{ProviderMetadata: inner})
	require.Equal(t, prismModel{ID: "x/big", Name: "Big"}, extractPrismModel(outer))
}

func TestLuaRouterForTitlesAndSummaries(t *testing.T) {
	t.Parallel()
	server := newChatServer(t, echoModel)
	coord, env := newLuaCoordinator(t, server, routerPlugin)
	router := config.SelectedModel{Provider: "router", Model: "auto"}
	coord.cfg.OverridePreferredModel(config.SelectedModelTypeSmall, router)

	sess, err := env.sessions.Create(t.Context(), DefaultSessionName)
	require.NoError(t, err)
	require.NoError(t, coord.SetSessionModel(t.Context(), sess.ID, router))
	_, err = coord.run(t.Context(), nil, nil, sess.ID, "hi")
	require.NoError(t, err)
	coord.GenerateTitle(t.Context(), sess.ID, "hi")
	sess, err = env.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Equal(t, "Some title", sess.Title)

	require.NoError(t, coord.Summarize(t.Context(), sess.ID, ""))
	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	summary := msgs[len(msgs)-1]
	require.True(t, summary.IsSummaryMessage)
	require.Contains(t, summary.Content().Text, "from other-model")
	require.Equal(t, "O", summary.PrismModelName)
}

func TestLuaRouterBehindARouter(t *testing.T) {
	t.Parallel()
	server := newChatServer(t, echoModel)
	coord, env := newLuaCoordinator(t, server, routerPlugin, `
		crush.provider("outer", { models = { { id = "auto" } }, route = function() return "router/auto" end })`)
	_, msgs, err := runOn(t, coord, env, "outer/auto", "hi")
	require.NoError(t, err)
	require.Equal(t, "from mock-model", msgs[len(msgs)-1].Content().Text)
	require.Equal(t, "mock/mock-model", msgs[len(msgs)-1].PrismModelID)
}

// Copilot bills what agents start apart, so a router that leads there must
// know who asks.
func TestLuaRouterKnowsSubagents(t *testing.T) {
	t.Parallel()
	coord, _ := newLuaCoordinator(t, newChatServer(t, echoModel), routerPlugin)
	router := config.SelectedModel{Provider: "router", Model: "auto"}
	require.NotEqual(t, coord.buildKeyFor(router, false), coord.buildKeyFor(router, true))
	demo := config.SelectedModel{Provider: "mock", Model: "mock-model"}
	require.Equal(t, coord.buildKeyFor(demo, false), coord.buildKeyFor(demo, true))
}
