package agent

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const httpPlugin = `
	local responses = {}
	crush.on("http_request", function(ev)
		assert(ev.method == "POST" and ev.url:find("^http://127.0.0.1"), ev.url)
		assert(ev.headers.authorization == "Bearer k", ev.headers.authorization)
		assert(crush.llm("Is this fine?") == "from mock-model", "asking a model in a handler")
		ev.headers["x-stainless-lang"] = nil
		ev.headers["x-added"] = "yes"
		ev.headers["x-number"] = 5
		ev.headers["user-agent"] = "plugin"
		ev.headers["bad name"] = "x"
		ev.headers["x-bad"] = "a\nb"
		ev.headers["x-table"] = {}
		ev.body = ev.body:gsub('"max_tokens":128', '"max_tokens":77')
		ev.url = "http://example.com"
	end)
	crush.on("http_response:mock", function(ev)
		responses[#responses + 1] = ev.provider .. " " .. ev.status .. " " .. ev.headers["x-ratelimit-remaining"]
	end)
	crush.on("seen.responses", function(ev) ev.responses = responses end)`

func TestHTTPEvents(t *testing.T) {
	t.Parallel()
	server := newChatServer(t, echoModel)
	coord, env := newLuaCoordinator(t, server, httpPlugin)
	_, _, err := runOn(t, coord, env, "mock/mock-reasoner", "hi")
	require.NoError(t, err)

	// The handler's own question comes first, as it was asked.
	require.Equal(t, []string{"mock-model", "mock-reasoner"}, server.models())
	question, request := server.all()[0], server.all()[1]
	require.Equal(t, "128", question.get("max_tokens"))
	require.Empty(t, question.header.Get("X-Added"))

	require.Equal(t, "77", request.get("max_tokens"))
	require.Equal(t, "yes", request.header.Get("X-Added"))
	require.Equal(t, "5", request.header.Get("X-Number"))
	require.Equal(t, "plugin", request.header.Get("User-Agent"))
	require.Empty(t, request.header.Get("X-Stainless-Lang"))
	require.NotEmpty(t, request.header.Get("X-Stainless-Os"), "what the plugin left alone stays")
	require.Equal(t, "Bearer k", request.header.Get("Authorization"))
	require.NotContains(t, request.header, "X-Bad")
	require.NotContains(t, request.header, "X-Table")

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		ev := coord.cfg.Plugins().Emit(t.Context(), "seen.responses", "", lua.Event{})
		responses, _ := ev["responses"].([]any)
		require.Contains(c, responses, "mock 200 7")
	}, 30*time.Second, 5*time.Millisecond)
}

// Every kind of provider shows its requests, whichever SDK sends them.
func TestHTTPEventsOfEveryProvider(t *testing.T) {
	t.Parallel()
	coord, _ := newLuaCoordinator(t, newChatServer(t, echoModel), `
		local seen = {}
		crush.on("http_request", function(ev)
			seen[ev.provider] = ev.body:sub(1, 1) == "{"
			ev.headers["x-plugin"] = ev.provider
		end)
		crush.on("seen.providers", function(ev) ev.providers = seen end)`)
	var got http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header
		http.Error(w, `{"error":{"message":"enough"}}`, http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)

	for _, pc := range []config.ProviderConfig{
		{ID: "completions", Type: catwalk.TypeCompletions},
		{ID: "messages", Type: catwalk.TypeMessages},
		{ID: "responses", Type: catwalk.TypeResponses},
		{ID: string(catwalk.InferenceProviderAzure)},
		{ID: string(catwalk.InferenceProviderGemini)},
	} {
		pc.BaseURL, pc.APIKey = server.URL, "k"
		provider, err := coord.buildProvider(pc, config.SelectedModel{}, false, pc.Type)
		require.NoError(t, err)
		model, err := provider.LanguageModel(t.Context(), "m")
		require.NoError(t, err)
		got = nil
		_, err = model.Generate(t.Context(), fantasy.Call{Prompt: fantasy.Prompt{fantasy.NewUserMessage("hi")}})
		require.Error(t, err)
		require.Equal(t, pc.ID, got.Get("X-Plugin"), pc.ID)
		seen := coord.cfg.Plugins().Emit(t.Context(), "seen.providers", "", lua.Event{})["providers"].(map[string]any)
		require.Equal(t, true, seen[pc.ID], pc.ID)
	}
}

func TestHTTPEventsLeaveSignedRequestsAlone(t *testing.T) {
	t.Parallel()
	coord, _ := newLuaCoordinator(t, newChatServer(t, echoModel), `
		crush.on("http_request", function(ev) ev.body = "changed" ev.headers.authorization = "changed" end)`)
	send := func(authorization string) (body, sent string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1", strings.NewReader("original"))
		require.NoError(t, err)
		req.Header.Set("Authorization", authorization)
		resp, err := coord.httpEvents("bedrock").do(req, func(req *http.Request) (*http.Response, error) {
			data, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, int64(len(data)), req.ContentLength)
			again, err := req.GetBody()
			require.NoError(t, err)
			copied, err := io.ReadAll(again)
			require.NoError(t, err)
			require.Equal(t, data, copied)
			body, sent = string(data), req.Header.Get("Authorization")
			return &http.Response{Body: http.NoBody}, nil
		})
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		return body, sent
	}
	body, sent := send("AWS4-HMAC-SHA256 Credential=x")
	require.Equal(t, "original", body)
	require.Equal(t, "AWS4-HMAC-SHA256 Credential=x", sent)
	body, sent = send("Bearer x")
	require.Equal(t, "changed", body)
	require.Equal(t, "changed", sent)
}

// Hyper compresses its requests, but plugins see the JSON.
func TestHTTPEventsBeforeCompression(t *testing.T) {
	t.Parallel()
	coord, _ := newLuaCoordinator(t, newChatServer(t, echoModel), `
		crush.on("http_request:hyper", function(ev) ev.headers["x-model"] = ev.body:match('"model":"([^"]+)"') end)`)
	var got http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header
		http.Error(w, `{"error":{"message":"enough"}}`, http.StatusForbidden)
	}))
	t.Cleanup(server.Close)
	provider, err := coord.buildOpenaiCompatProvider(server.URL, "k", nil, nil, "hyper", false, catwalk.TypeCompletions)
	require.NoError(t, err)
	model, err := provider.LanguageModel(t.Context(), "m")
	require.NoError(t, err)
	_, err = model.Generate(t.Context(), fantasy.Call{Prompt: fantasy.Prompt{fantasy.NewUserMessage(strings.Repeat("long ", 1000))}})
	require.Error(t, err)
	require.Equal(t, "br", got.Get("Content-Encoding"))
	require.Equal(t, "m", got.Get("X-Model"))
}
