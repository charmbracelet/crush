package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
)

// scriptedModel is a [fantasy.LanguageModel] whose stream answers come from
// stream, indexed by a 1-based call count.
type scriptedModel struct {
	calls  atomic.Int64
	stream func(call int64) (fantasy.StreamResponse, error)
}

func (m *scriptedModel) Generate(context.Context, fantasy.Call) (*fantasy.Response, error) {
	return &fantasy.Response{}, nil
}

func (m *scriptedModel) Stream(_ context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
	return m.stream(m.calls.Add(1))
}

func (m *scriptedModel) GenerateObject(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return &fantasy.ObjectResponse{}, nil
}

func (m *scriptedModel) StreamObject(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, nil
}

func (m *scriptedModel) Provider() string { return "copilot" }
func (m *scriptedModel) Model() string    { return "mock-model" }

func textStream(text string) fantasy.StreamResponse {
	return func(yield func(fantasy.StreamPart) bool) {
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "0"})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "0", Delta: text})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "0"})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
	}
}

func forbiddenPartStream() fantasy.StreamResponse {
	return func(yield func(fantasy.StreamPart) bool) {
		yield(fantasy.StreamPart{
			Type:  fantasy.StreamPartTypeError,
			Error: &fantasy.ProviderError{StatusCode: http.StatusForbidden, Message: "forbidden"},
		})
	}
}

func forbiddenProviderError() *fantasy.ProviderError {
	return &fantasy.ProviderError{StatusCode: http.StatusForbidden, Message: "forbidden"}
}

// A Copilot 403 marks the error as an auth failure so fantasy calls
// OnAuthRefresh once and retries the request.
func TestCopilotAuthModel_RefreshesOnceAndRetries(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		fail func() (fantasy.StreamResponse, error)
	}{
		{
			name: "error returned from Stream",
			fail: func() (fantasy.StreamResponse, error) {
				return nil, forbiddenProviderError()
			},
		},
		{
			name: "error part emitted by Stream",
			fail: func() (fantasy.StreamResponse, error) {
				return forbiddenPartStream(), nil
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			inner := &scriptedModel{stream: func(call int64) (fantasy.StreamResponse, error) {
				if call == 1 {
					return tc.fail()
				}
				return textStream("done"), nil
			}}
			var refreshes atomic.Int64
			result, err := fantasy.NewAgent(newCopilotAuthModel(inner)).Stream(t.Context(), fantasy.AgentStreamCall{
				Prompt: "hi",
				OnAuthRefresh: func(_ context.Context, providerErr *fantasy.ProviderError) error {
					require.Equal(t, http.StatusForbidden, providerErr.StatusCode)
					require.True(t, providerErr.AuthError)
					refreshes.Add(1)
					return nil
				},
			})
			require.NoError(t, err)
			require.Equal(t, "done", result.Response.Content.Text())
			require.Equal(t, int64(1), refreshes.Load(), "the token refreshes once")
			require.Equal(t, int64(2), inner.calls.Load(), "the request retries once")
		})
	}
}

// A Copilot 403 that survives the refresh retries at most once and does not
// loop even though the wrapped error is still marked as an auth failure.
func TestCopilotAuthModel_PersistentForbiddenRetriesOnce(t *testing.T) {
	t.Parallel()

	inner := &scriptedModel{stream: func(int64) (fantasy.StreamResponse, error) {
		return forbiddenPartStream(), nil
	}}
	var refreshes atomic.Int64
	var retries atomic.Int64
	_, err := fantasy.NewAgent(newCopilotAuthModel(inner)).Stream(t.Context(), fantasy.AgentStreamCall{
		Prompt: "hi",
		OnRetry: func(*fantasy.ProviderError, time.Duration) {
			retries.Add(1)
		},
		OnAuthRefresh: func(context.Context, *fantasy.ProviderError) error {
			refreshes.Add(1)
			return nil
		},
	})
	require.Error(t, err)
	var providerErr *fantasy.ProviderError
	require.ErrorAs(t, err, &providerErr)
	require.Equal(t, http.StatusForbidden, providerErr.StatusCode)
	require.True(t, providerErr.AuthError)
	require.Equal(t, int64(1), refreshes.Load(), "only one refresh-and-retry cycle runs")
	require.Equal(t, int64(2), inner.calls.Load(), "the request runs at most twice")
	require.Zero(t, retries.Load(), "a 403 is not retried with backoff")
}

// Without the Copilot wrapper a 403 is not marked, so fantasy does not call
// OnAuthRefresh and does not retry.
func TestForbiddenWithoutCopilotWrapperDoesNotRefresh(t *testing.T) {
	t.Parallel()

	inner := &scriptedModel{stream: func(int64) (fantasy.StreamResponse, error) {
		return forbiddenPartStream(), nil
	}}
	var refreshes atomic.Int64
	_, err := fantasy.NewAgent(inner).Stream(t.Context(), fantasy.AgentStreamCall{
		Prompt: "hi",
		OnAuthRefresh: func(context.Context, *fantasy.ProviderError) error {
			refreshes.Add(1)
			return nil
		},
	})
	require.Error(t, err)
	require.Zero(t, refreshes.Load())
	require.Equal(t, int64(1), inner.calls.Load())
}

func TestMarkCopilotForbiddenLeavesOtherErrorsAlone(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
		err := &fantasy.ProviderError{StatusCode: status}
		marked := markCopilotForbidden(err)
		require.Same(t, err, marked)
		require.False(t, err.AuthError)
	}

	require.Nil(t, markCopilotForbidden(nil))

	plain := fmt.Errorf("boom")
	require.Same(t, plain, markCopilotForbidden(plain))

	already := &fantasy.ProviderError{StatusCode: http.StatusForbidden, AuthError: true}
	require.Same(t, already, markCopilotForbidden(already))
}

func TestIsRejectedCredential(t *testing.T) {
	t.Parallel()

	copilot := Model{ModelCfg: config.SelectedModel{Provider: "copilot"}, OAuth: true}
	nonOAuthCopilot := Model{ModelCfg: config.SelectedModel{Provider: "copilot"}}
	otherOAuth := Model{ModelCfg: config.SelectedModel{Provider: "other"}, OAuth: true}

	for _, tc := range []struct {
		name  string
		err   error
		model Model
		want  bool
	}{
		{"copilot 403 with OAuth", forbiddenProviderError(), copilot, true},
		{"copilot wrapped 403 with OAuth", fmt.Errorf("request failed: %w", forbiddenProviderError()), copilot, true},
		{"copilot 403 without OAuth", forbiddenProviderError(), nonOAuthCopilot, false},
		{"other provider 403 with OAuth", forbiddenProviderError(), otherOAuth, false},
		{"copilot 401 with OAuth", &fantasy.ProviderError{StatusCode: http.StatusUnauthorized}, copilot, true},
		{"other provider 401 with OAuth", &fantasy.ProviderError{StatusCode: http.StatusUnauthorized}, otherOAuth, true},
		{"copilot 500 with OAuth", &fantasy.ProviderError{StatusCode: http.StatusInternalServerError}, copilot, false},
		{"nil error", nil, copilot, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, isRejectedCredential(tc.err, tc.model))
		})
	}
}

// A rejected Copilot 403 after the refresh prompt asks the user to sign in
// again; non-Copilot or non-OAuth 403s do not.
func TestRejectedCredentialAsksForSignIn(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		provider string
		oauth    bool
		status   int
		want     bool
	}{
		{"copilot 403 with OAuth", "copilot", true, http.StatusForbidden, true},
		{"copilot 403 without OAuth", "copilot", false, http.StatusForbidden, false},
		{"other provider 403 with OAuth", "other", true, http.StatusForbidden, false},
		{"copilot 401 with OAuth", "copilot", true, http.StatusUnauthorized, true},
		{"copilot 401 without OAuth", "copilot", false, http.StatusUnauthorized, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := testEnv(t)
			coord := newTestCoordinator(t, env, tc.provider, config.ProviderConfig{ID: tc.provider})
			notifier := &recordNotifier{}
			coord.notify = notifier
			parent, err := env.sessions.Create(t.Context(), "parent")
			require.NoError(t, err)
			agent := newMockAgent(tc.provider, 128, func(context.Context, SessionAgentCall) (*fantasy.AgentResult, error) {
				return nil, &fantasy.ProviderError{StatusCode: tc.status}
			})
			agent.model.OAuth = tc.oauth

			_, err = coord.runSubAgent(t.Context(), subAgentParams{
				Agent:          agent,
				SessionID:      parent.ID,
				AgentMessageID: "message",
				ToolCallID:     "call",
				Prompt:         "go",
				SessionTitle:   "sub",
			})
			require.NoError(t, err)

			events := notifier.byType(notify.TypeReAuthenticate)
			if !tc.want {
				require.Empty(t, events)
				return
			}
			require.Len(t, events, 1)
			require.Equal(t, tc.provider, events[0].ProviderID)
		})
	}
}

// copilotRoundTripper adapts a function to [http.RoundTripper].
type copilotRoundTripper func(*http.Request) (*http.Response, error)

func (f copilotRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// stubCopilotTokenEndpoint answers GitHub's Copilot session token exchange
// from memory so a test can observe a refresh without reaching GitHub.
func stubCopilotTokenEndpoint(t *testing.T, token string) *atomic.Int64 {
	t.Helper()

	var calls atomic.Int64
	original := http.DefaultTransport
	http.DefaultTransport = copilotRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" || req.URL.Path != "/copilot_internal/v2/token" {
			return original.RoundTrip(req)
		}
		calls.Add(1)
		body := fmt.Sprintf(`{"token":%q,"expires_at":%d}`, token, time.Now().Add(time.Hour).Unix())
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = original })
	return &calls
}

// copilotAPIServer answers Copilot chat completion requests. It accepts only
// the Authorization value in accept (when non-empty) and returns HTTP 403
// "forbidden" to every other request, like a rejected session token.
type copilotAPIServer struct {
	*httptest.Server
	accept string

	mu    sync.Mutex
	auths []string
}

func newCopilotAPIServer(t *testing.T, accept string) *copilotAPIServer {
	t.Helper()

	s := &copilotAPIServer{accept: accept}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		auth := r.Header.Get("Authorization")

		const chunk = `{"id":"c","object":"chat.completion.chunk","created":0,"model":"mock-model","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}`
		// Title generation runs in the background on the first user
		// message, on the same provider. Answer it without recording so
		// assertions see only the turn's own requests.
		if strings.Contains(string(body), "Generate a concise title") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: "+chunk+"\n\n", `{"role":"assistant","content":"Title"}`, "null")
			fmt.Fprintf(w, "data: "+chunk+"\n\n", `{}`, `"stop"`)
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}

		s.mu.Lock()
		s.auths = append(s.auths, auth)
		s.mu.Unlock()

		if accept == "" || auth != accept {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"forbidden","type":"forbidden"}}`))
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: "+chunk+"\n\n", `{"role":"assistant","content":"done"}`, "null")
		fmt.Fprintf(w, "data: "+chunk+"\n\n", `{}`, `"stop"`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *copilotAPIServer) authorizations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.auths...)
}

// copilotRunConfig builds a hermetic config selecting providerID/model for
// both model slots, with an optional OAuth credential.
func copilotRunConfig(providerID, baseURL string, token *oauth.Token) string {
	apiKey := "api-key"
	oauthField := ""
	if token != nil {
		apiKey = token.AccessToken
		oauthField = fmt.Sprintf(`,
      "oauth": {"access_token": %q, "refresh_token": %q, "expires_in": %d, "expires_at": %d}`,
			token.AccessToken, token.RefreshToken, token.ExpiresIn, token.ExpiresAt)
	}
	return fmt.Sprintf(`{
  "options": {"disable_default_providers": true, "disable_provider_auto_update": true},
  "providers": {
    %q: {"id": %q, "name": "GitHub Copilot", "type": "openai-compat",
      "base_url": %q, "api_key": %q%s,
      "models": [{"id": "mock-model", "name": "Mock", "context_window": 8192, "default_max_tokens": 128}]}
  },
  "models": {"large": {"provider": %q, "model": "mock-model"},
             "small": {"provider": %q, "model": "mock-model"}}
}`, providerID, providerID, baseURL, apiKey, oauthField, providerID, providerID)
}

// newRunTestCoordinator builds a real coder agent and coordinator around the
// given config, with notifications recorded for assertions.
func newRunTestCoordinator(t *testing.T, cfgJSON string) (*coordinator, fakeEnv, *recordNotifier) {
	t.Helper()

	env := testEnv(t)
	require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "crush.json"), []byte(cfgJSON), 0o644))

	cfg, err := config.Init(t.Context(), env.workingDir, "", false)
	require.NoError(t, err)
	cfg.SetupAgents()

	notifier := &recordNotifier{}
	coord := &coordinator{
		cfg:         cfg,
		sessions:    env.sessions,
		messages:    env.messages,
		permissions: env.permissions,
		history:     env.history,
		filetracker: *env.filetracker,
		agents:      make(map[string]SessionAgent),
		notify:      notifier,
	}
	p, err := loadPrompt(cfg, "coder", prompt.WithWorkingDir(env.workingDir))
	require.NoError(t, err)
	agent, err := coord.buildAgent(t.Context(), &coord.readyWg, p, cfg.Config().Agents[config.AgentCoder], false)
	require.NoError(t, err)
	coord.mainAgent = agent
	coord.mainAgentName = config.AgentCoder
	coord.agents[config.AgentCoder] = agent
	require.NoError(t, coord.readyWg.Wait())
	return coord, env, notifier
}

// waitForTitles drains the background title generation a first turn starts,
// so no goroutine is still using the stubbed transport when it is restored.
func waitForTitles(t *testing.T, coord *coordinator) {
	t.Helper()
	sa, ok := coord.mainAgent.(*sessionAgent)
	require.True(t, ok)
	require.True(t, sa.titles.wait(5*time.Second), "background title generation must finish")
}

// A Copilot 403 through a normal run refreshes the session token once and
// retries with the new token, succeeding without a sign-in prompt.
func TestCopilotForbiddenRefreshesSessionTokenAndRetries(t *testing.T) {
	const newToken = "new-session-token"
	api := newCopilotAPIServer(t, "Bearer "+newToken)
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	t.Setenv("CRUSH_GLOBAL_DATA", t.TempDir())

	// Build the coordinator before swapping http.DefaultTransport so the
	// shared web-tool transport clones the real default, not the stub.
	coord, env, notifier := newRunTestCoordinator(t, copilotRunConfig("copilot", api.URL, &oauth.Token{
		AccessToken:  "old-session-token",
		RefreshToken: "github-token",
		ExpiresIn:    3600,
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
	}))
	exchanges := stubCopilotTokenEndpoint(t, newToken)
	sess, err := env.sessions.Create(t.Context(), "copilot")
	require.NoError(t, err)

	_, err = coord.run(t.Context(), nil, nil, sess.ID, "hello")
	waitForTitles(t, coord)
	require.NoError(t, err)
	require.Equal(t, []string{"Bearer old-session-token", "Bearer " + newToken}, api.authorizations())
	require.Equal(t, int64(1), exchanges.Load(), "the session token is refreshed once")
	require.Empty(t, notifier.byType(notify.TypeReAuthenticate), "a recovered turn asks for no sign-in")

	pc, ok := coord.cfg.Config().Providers.Get("copilot")
	require.True(t, ok)
	require.NotNil(t, pc.OAuthToken)
	require.Equal(t, newToken, pc.OAuthToken.AccessToken)
	require.Equal(t, newToken, pc.APIKey)
}

// A Copilot 403 that the refreshed token still gets retries once, then asks
// the user to sign in again without looping.
func TestCopilotForbiddenAfterRefreshAsksToSignIn(t *testing.T) {
	const newToken = "new-session-token"
	api := newCopilotAPIServer(t, "")
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	t.Setenv("CRUSH_GLOBAL_DATA", t.TempDir())

	coord, env, notifier := newRunTestCoordinator(t, copilotRunConfig("copilot", api.URL, &oauth.Token{
		AccessToken:  "old-session-token",
		RefreshToken: "github-token",
		ExpiresIn:    3600,
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
	}))
	exchanges := stubCopilotTokenEndpoint(t, newToken)
	sess, err := env.sessions.Create(t.Context(), "copilot")
	require.NoError(t, err)

	_, err = coord.run(t.Context(), nil, nil, sess.ID, "hello")
	waitForTitles(t, coord)
	require.Error(t, err)
	var providerErr *fantasy.ProviderError
	require.ErrorAs(t, err, &providerErr)
	require.Equal(t, http.StatusForbidden, providerErr.StatusCode)
	require.True(t, providerErr.AuthError)

	require.Equal(t, []string{"Bearer old-session-token", "Bearer " + newToken}, api.authorizations(),
		"a persistent 403 retries once after refreshing and stops")
	require.Equal(t, int64(1), exchanges.Load())

	events := notifier.byType(notify.TypeReAuthenticate)
	require.Len(t, events, 1)
	require.Equal(t, "copilot", events[0].ProviderID)

	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	var finish *message.Finish
	for i := range msgs {
		if f := msgs[i].FinishPart(); f != nil && f.Reason == message.FinishReasonError {
			finish = f
			break
		}
	}
	require.NotNil(t, finish)
	require.Equal(t, "Unauthorized", finish.Message)
	require.Contains(t, finish.Details, `crush login copilot --force`)
}

// A 403 from a non-Copilot provider, or from Copilot without OAuth, is not
// treated as a rejected session token and neither refreshes nor asks for a
// sign-in.
func TestForbiddenFromOtherProviderOrNonOAuthDoesNotRefreshOrAskToSignIn(t *testing.T) {
	for _, tc := range []struct {
		name       string
		providerID string
		token      *oauth.Token
		wantAuth   string
	}{
		{
			name:       "non-Copilot OAuth provider",
			providerID: "mock",
			token: &oauth.Token{
				AccessToken:  "old-session-token",
				RefreshToken: "refresh-token",
				ExpiresIn:    3600,
				ExpiresAt:    time.Now().Add(time.Hour).Unix(),
			},
			wantAuth: "Bearer old-session-token",
		},
		{
			name:       "Copilot without OAuth",
			providerID: "copilot",
			wantAuth:   "Bearer api-key",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
			t.Setenv("CRUSH_GLOBAL_DATA", t.TempDir())
			api := newCopilotAPIServer(t, "")

			coord, env, notifier := newRunTestCoordinator(t, copilotRunConfig(tc.providerID, api.URL, tc.token))
			exchanges := stubCopilotTokenEndpoint(t, "new-session-token")
			sess, err := env.sessions.Create(t.Context(), "forbidden")
			require.NoError(t, err)

			_, err = coord.run(t.Context(), nil, nil, sess.ID, "hello")
			waitForTitles(t, coord)
			require.Error(t, err)
			require.Equal(t, []string{tc.wantAuth}, api.authorizations(),
				"a 403 outside Copilot OAuth must not be retried")
			require.Zero(t, exchanges.Load(), "no token exchange may run")
			require.Empty(t, notifier.byType(notify.TypeReAuthenticate), "no sign-in prompt")
		})
	}
}

// Manual summarization shares the model wrapper and OnAuthRefresh callback,
// so a Copilot 403 there also refreshes and retries once.
func TestCopilotForbiddenDuringSummarizeRefreshesAndRetries(t *testing.T) {
	const newToken = "new-session-token"
	api := newCopilotAPIServer(t, "Bearer "+newToken)
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	t.Setenv("CRUSH_GLOBAL_DATA", t.TempDir())

	coord, env, notifier := newRunTestCoordinator(t, copilotRunConfig("copilot", api.URL, &oauth.Token{
		AccessToken:  "old-session-token",
		RefreshToken: "github-token",
		ExpiresIn:    3600,
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
	}))
	exchanges := stubCopilotTokenEndpoint(t, newToken)

	sess, err := env.sessions.Create(t.Context(), "copilot")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 4, 5_000)

	require.NoError(t, coord.Summarize(t.Context(), sess.ID, ""))
	require.Equal(t, []string{"Bearer old-session-token", "Bearer " + newToken}, api.authorizations())
	require.Equal(t, int64(1), exchanges.Load())
	require.Empty(t, notifier.byType(notify.TypeReAuthenticate))

	updated, err := env.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.NotEmpty(t, updated.SummaryMessageID)
}

// A Copilot 403 that survives the summarize refresh asks the user to sign in
// again too, rather than only failing the command.
func TestCopilotForbiddenDuringSummarizeAsksToSignIn(t *testing.T) {
	const newToken = "new-session-token"
	api := newCopilotAPIServer(t, "")
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	t.Setenv("CRUSH_GLOBAL_DATA", t.TempDir())

	coord, env, notifier := newRunTestCoordinator(t, copilotRunConfig("copilot", api.URL, &oauth.Token{
		AccessToken:  "old-session-token",
		RefreshToken: "github-token",
		ExpiresIn:    3600,
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
	}))
	exchanges := stubCopilotTokenEndpoint(t, newToken)

	sess, err := env.sessions.Create(t.Context(), "copilot")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 4, 5_000)

	err = coord.Summarize(t.Context(), sess.ID, "")
	require.Error(t, err)
	var providerErr *fantasy.ProviderError
	require.ErrorAs(t, err, &providerErr)
	require.Equal(t, http.StatusForbidden, providerErr.StatusCode)

	require.Equal(t, []string{"Bearer old-session-token", "Bearer " + newToken}, api.authorizations())
	require.Equal(t, int64(1), exchanges.Load())

	events := notifier.byType(notify.TypeReAuthenticate)
	require.Len(t, events, 1)
	require.Equal(t, "copilot", events[0].ProviderID)
}
