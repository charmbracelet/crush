package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A subagent outlives the credential it was built with: a refresh renews the
// credential and revokes the old one while the subagent keeps working. The
// refresh rebuilds the models every agent shares, so the subagent's retry
// must go out with the renewed credential rather than the rejected one.
//
// The key comes from a custom provider's api_key command, which runs once per
// refusal and whose output is sent as is, never expanded again.
func TestSubAgentRetriesWithRenewedCredential(t *testing.T) {
	for _, tc := range []struct{ name, renewed string }{
		{"plain", "second"},
		{"variable", "sec$ond"},
		{"command", "x$(echo PWNED)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var runsBefore int
			r := newKeyRenewalTest(t, http.StatusUnauthorized, tc.renewed, func(r *keyRenewalTest) {
				assert.NoError(t, os.WriteFile(r.keyFile, []byte(tc.renewed), 0o600))
				runsBefore = r.keyRuns(t)
			})

			r.run(t)
			require.Equal(t, []string{"Bearer first", "Bearer " + tc.renewed}, r.requests())
			require.Equal(t, 1, r.keyRuns(t)-runsBefore, "the key command runs once per refusal")
			pc, ok := r.coord.cfg.Config().Providers.Get("mock")
			require.True(t, ok)
			require.Equal(t, r.template, pc.APIKey, "the config keeps the template, not the key")
		})
	}
}

// The turn's refresh callback holds the provider as it was when the turn
// began. A provider edited since must keep the edit and supply the new key.
func TestRenewedCredentialKeepsProviderChangedMidTurn(t *testing.T) {
	r := newKeyRenewalTest(t, http.StatusUnauthorized, "entered", func(r *keyRenewalTest) {
		providers := r.coord.cfg.Config().Providers
		pc, _ := providers.Get("mock")
		pc.APIKey, pc.Name = "entered", "Renamed"
		providers.Set("mock", pc)
	})

	r.run(t)
	require.Equal(t, []string{"Bearer first", "Bearer entered"}, r.requests())
	pc, ok := r.coord.cfg.Config().Providers.Get("mock")
	require.True(t, ok)
	require.Equal(t, "entered", pc.APIKey)
	require.Equal(t, "Renamed", pc.Name)
}

// keyCommand is an api_key that prints the file key and counts its runs. It
// runs in the working directory.
const keyCommand = "$(echo run >> runs; cat key)"

// newKeyCommandCoordinator gives the mock provider, whose large and small
// models have a build each, an api_key from the config file. The key file
// holds "first". Nothing is built with that key yet.
func newKeyCommandCoordinator(t *testing.T, apiKey string) *coordinator {
	t.Helper()
	c, env := newOverrideTestCoordinator(t)
	writeWorkingFile(t, c, "key", "first")
	cfg := strings.Replace(overrideTestConfig, `"test-key"`, strconv.Quote(apiKey), 1)
	require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "crush.json"), []byte(cfg), 0o644))
	require.NoError(t, c.cfg.ReloadFromDisk(t.Context()))
	_ = os.Remove(filepath.Join(env.workingDir, "runs"))
	return c
}

func writeWorkingFile(t *testing.T, c *coordinator, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(c.cfg.WorkingDir(), name), []byte(content), 0o600))
}

func commandRuns(t *testing.T, c *coordinator) int {
	t.Helper()
	runs, err := os.ReadFile(filepath.Join(c.cfg.WorkingDir(), "runs"))
	if !os.IsNotExist(err) {
		require.NoError(t, err)
	}
	return strings.Count(string(runs), "run")
}

func liveProvider(t *testing.T, c *coordinator, id string) config.ProviderConfig {
	t.Helper()
	pc, ok := c.cfg.Config().Providers.Get(id)
	require.True(t, ok)
	return pc
}

// Every build of a provider shares one run of its key command, which runs
// again only when the template or the resolver changes.
func TestBuildsShareOneResolvedKey(t *testing.T) {
	t.Parallel()
	c := newKeyCommandCoordinator(t, keyCommand)

	models := c.mainModels()
	require.NotEqual(t, buildID(models.Large.Model), buildID(models.Small.Model))
	require.Equal(t, 1, commandRuns(t, c), "two builds, one run")

	// Neither another provider's refusal nor an unrelated config change
	// concerns this key.
	require.NoError(t, c.refreshAPIKey("other"))
	c.cfg.OverridePreferredModel(config.SelectedModelTypeSmall, config.SelectedModel{Provider: "mock", Model: "mock-thinker"})
	rebuilt := c.mainModels()
	require.NotEqual(t, buildID(models.Large.Model), buildID(rebuilt.Large.Model))
	require.Equal(t, 1, commandRuns(t, c))

	require.NoError(t, c.cfg.ReloadFromDisk(t.Context()))
	before := commandRuns(t, c) // Loading runs the command too.
	c.mainModels()
	require.Equal(t, 1, commandRuns(t, c)-before, "a reload resolves again")

	pc := liveProvider(t, c, "mock")
	pc.APIKey = "entered"
	require.Equal(t, "entered", c.resolveAPIKey(pc))
}

// A key command that starts failing must not take the working key away from
// a later build, and one that never worked must not stop a local provider.
func TestFailingKeyCommandKeepsLastGoodKey(t *testing.T) {
	t.Parallel()
	c := newKeyCommandCoordinator(t, keyCommand)
	before := c.mainModels().Large

	require.NoError(t, os.Remove(filepath.Join(c.cfg.WorkingDir(), "key")))
	require.Error(t, c.refreshAPIKey("mock"))
	require.Equal(t, buildID(before.Model), buildID(before.latest()), "a failed refresh rebuilds nothing")
	require.NoError(t, c.rebuildModels(t.Context()))
	require.Equal(t, "first", c.resolveAPIKey(liveProvider(t, c, "mock")))

	local := newKeyCommandCoordinator(t, "$(exit 3)")
	require.NoError(t, local.rebuildModels(t.Context()))
	require.Empty(t, local.resolveAPIKey(liveProvider(t, local, "mock")))
}

// Some providers answer an expired key with 403. The turn fails, and the next
// one resolves the key again and works.
func TestForbiddenKeyIsResolvedForTheNextTurn(t *testing.T) {
	var runsBefore int
	r := newKeyRenewalTest(t, http.StatusForbidden, "second", func(r *keyRenewalTest) {
		assert.NoError(t, os.WriteFile(r.keyFile, []byte("second"), 0o600))
		runsBefore = r.keyRuns(t)
	})

	require.True(t, r.turn(t).IsError)
	r.run(t)
	require.Equal(t, []string{"Bearer first", "Bearer second"}, r.requests())
	require.Equal(t, 1, r.keyRuns(t)-runsBefore)
}

// A 403 may also mean the key has no access to the model. Resolving again
// does not help then, so each failed turn costs one run and no retry.
func TestRepeatedForbiddenRunsTheKeyCommandOncePerTurn(t *testing.T) {
	r := newKeyRenewalTest(t, http.StatusForbidden, "never", func(*keyRenewalTest) {})
	before := r.keyRuns(t)
	for turn := 1; turn <= 3; turn++ {
		require.True(t, r.turn(t).IsError)
		require.Len(t, r.requests(), turn, "a 403 is not retried")
		r.coord.mainModels()
		r.coord.mainModels()
		require.Equal(t, turn, r.keyRuns(t)-before)
	}
}

// Compacting fails outside a turn, and needs a fresh key afterwards as well.
func TestForbiddenSummaryExpiresKey(t *testing.T) {
	r := newKeyRenewalTest(t, http.StatusForbidden, "never", func(*keyRenewalTest) {})
	sess, err := r.env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = r.env.messages.Create(t.Context(), sess.ID, message.CreateMessageParams{
		Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "hello"}},
	})
	require.NoError(t, err)

	err = r.sub.Summarize(t.Context(), sess.ID, r.coord.mainModels().Large, "", nil, nil)
	require.True(t, isForbidden(err), err)
	require.True(t, r.coord.resolvedKeyFor("mock").stale.Load())
}

// Titles do not go through a turn, so a small model on another provider has
// its refused key resolved again too. The turn's own provider is left to it.
func TestRefusedTitleExpiresOtherProvidersKey(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			r := newKeyRenewalTest(t, status, "never", func(*keyRenewalTest) {})
			cfg := r.coord.cfg.Config()
			other := liveProvider(t, r.coord, "mock")
			other.ID = "other"
			cfg.Providers.Set("other", other)
			cfg.Models[config.SelectedModelTypeSmall] = config.SelectedModel{Provider: "other", Model: "mock-model"}
			sess, err := r.env.sessions.Create(t.Context(), "Untitled")
			require.NoError(t, err)

			r.sub.GenerateTitle(t.Context(), sess.ID, "hello")
			require.True(t, r.coord.resolvedKeyFor("other").stale.Load())
			require.False(t, r.coord.resolvedKeyFor("mock").stale.Load())
		})
	}
}

// A refused key stays as the fallback when resolving it again gives nothing
// better, and the command is not run again until the next refusal.
func TestExpiredKeyFallsBackToLastGoodKey(t *testing.T) {
	t.Parallel()
	c := newKeyCommandCoordinator(t, keyCommand)
	model := c.mainModels().Large
	for _, breakKey := range []func(){
		func() { writeWorkingFile(t, c, "key", "") },
		func() { require.NoError(t, os.Remove(filepath.Join(c.cfg.WorkingDir(), "key"))) },
	} {
		breakKey()
		before := commandRuns(t, c)
		model.expireKey()
		require.Equal(t, "first", c.resolveAPIKey(liveProvider(t, c, "mock")))
		require.Equal(t, "first", c.resolveAPIKey(liveProvider(t, c, "mock")))
		require.Equal(t, 1, commandRuns(t, c)-before)
	}
}

// A refused turn must not wait for a key command that another session's build
// is running, which holds the key's lock.
func TestExpiringAKeyDoesNotWaitForItsCommand(t *testing.T) {
	t.Parallel()
	c := newKeyCommandCoordinator(t, keyCommand)
	model := c.mainModels().Large
	key := c.resolvedKeyFor("mock")
	key.mu.Lock()
	expired := make(chan struct{})
	go func() {
		defer close(expired)
		model.expireKey()
	}()
	select {
	case <-expired:
	case <-time.After(10 * time.Second):
		t.Error("expireKey waited for the key's lock")
	}
	key.mu.Unlock()
	<-expired
}

// A refresh already deals with an earlier refusal.
func TestRefreshedKeyIsNotResolvedAgain(t *testing.T) {
	t.Parallel()
	c := newKeyCommandCoordinator(t, keyCommand)
	model := c.mainModels().Large
	before := commandRuns(t, c)
	model.expireKey()
	require.NoError(t, c.refreshAPIKey("mock"))
	require.Equal(t, "first", c.resolveAPIKey(liveProvider(t, c, "mock")))
	require.Equal(t, 1, commandRuns(t, c)-before)
}

// A catalog's "$VAR" key is unset for anyone who signs in instead, so that
// must not warn on every build.
func TestUnsetKeyVariableIsNoWarning(t *testing.T) {
	c := newKeyCommandCoordinator(t, "$CRUSH_TEST_UNSET_KEY")
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	require.Empty(t, c.resolveAPIKey(liveProvider(t, c, "mock")))
	require.Contains(t, logs.String(), "Failed to resolve API key")
	require.NotContains(t, logs.String(), "level=WARN")
}

// A command that succeeds without printing anything has given no key, so
// the next build asks it again.
func TestEmptyKeyIsNotCached(t *testing.T) {
	t.Parallel()
	c := newKeyCommandCoordinator(t, keyCommand)
	writeWorkingFile(t, c, "key", "")
	pc := liveProvider(t, c, "mock")
	require.Empty(t, c.resolveAPIKey(pc))
	require.ErrorIs(t, c.refreshAPIKey("mock"), errEmptyAPIKey)

	writeWorkingFile(t, c, "key", "late")
	require.Equal(t, "late", c.resolveAPIKey(pc))
}

// Requests refused together share one run of the key command, a cancelled
// one stops waiting for it, and a key entered meanwhile wins over its result.
func TestKeyRefreshSharesOneRunAndHonorsCancel(t *testing.T) {
	t.Parallel()
	c := newKeyCommandCoordinator(t, "unused")
	pc := liveProvider(t, c, "mock")
	// The run blocks until the test creates the release file.
	pc.APIKey = "$(echo run >> runs; until [ -f release ]; do sleep 0.05; done; cat key)"
	c.cfg.Config().Providers.Set("mock", pc)
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(c.cfg.WorkingDir(), "release"), nil, 0o600) })

	const callers = 5
	joined := make(chan struct{}, callers)
	canceledCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	canceled, others := make(chan error, 1), make(chan error, callers-1)
	refuse := func(ctx context.Context, result chan<- error) {
		result <- c.retryAfterUnauthorized(&joinedCtx{Context: ctx, joined: joined}, pc, nil)
	}
	go refuse(canceledCtx, canceled)
	for range callers - 1 {
		go refuse(t.Context(), others)
	}
	for range callers {
		receive(t, joined, "callers to join the refresh")
	}
	// The run has read the old key once its command has started.
	require.Eventually(t, func() bool { return commandRuns(t, c) > 0 }, 30*time.Second, 5*time.Millisecond)

	cancel()
	require.ErrorIs(t, receive(t, canceled, "the cancelled caller"), context.Canceled)
	require.Empty(t, others, "the others still wait for the command")

	entered := pc
	entered.APIKey = "entered"
	c.cfg.Config().Providers.Set("mock", entered)
	writeWorkingFile(t, c, "release", "")
	for range callers - 1 {
		require.NoError(t, receive(t, others, "the shared refresh"))
	}
	require.Equal(t, 1, commandRuns(t, c))
	require.Equal(t, "entered", c.resolveAPIKey(liveProvider(t, c, "mock")))
}

// Credits fetches send the resolved Hyper key the models use, without
// running the key command each time. HYPER_API_KEY still comes first.
func TestHyperCreditsUseTheSharedKey(t *testing.T) {
	t.Setenv("HYPER_API_KEY", "")
	c := newKeyCommandCoordinator(t, "unused")
	c.cfg.Config().Providers.Set("hyper", config.ProviderConfig{ID: "hyper", APIKey: keyCommand})

	require.Equal(t, "first", c.hyperAPIKey())
	require.Equal(t, "first", c.hyperAPIKey())
	require.Equal(t, 1, commandRuns(t, c))

	writeWorkingFile(t, c, "key", "second")
	require.NoError(t, c.refreshAPIKey("hyper"))
	require.Equal(t, "second", c.hyperAPIKey())

	t.Setenv("HYPER_API_KEY", "from-env")
	require.Equal(t, "from-env", c.hyperAPIKey())
}

// A key command may need the AWS login, so it runs again after one.
func TestAWSLoginResolvesKeyAgain(t *testing.T) {
	t.Parallel()
	c := newKeyCommandCoordinator(t, keyCommand)
	broker := pubsub.NewBroker[notify.Notification]()
	t.Cleanup(broker.Shutdown)
	c.notify = broker
	pc := liveProvider(t, c, "mock")
	require.Equal(t, "first", c.resolveAPIKey(pc))

	pc.AWSAuthRefresh = "echo second > key"
	require.NoError(t, c.loginAWS(pc))
	require.Equal(t, "second", c.resolveAPIKey(pc))
}

// A literal key that only looks like a template fails to resolve. No part of
// it may reach the log, while a command that fails still says why.
func TestKeyFailureHidesLiteralKeys(t *testing.T) {
	c, _ := newOverrideTestCoordinator(t)
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	for _, tc := range []struct{ name, key, want string }{
		{"unclosed", "LEAKA${LEAKB", "could not be expanded"},
		{"unset", "LEAKA${LEAKB:?LEAKC}", "could not be expanded"},
		{"no such command", "LEAKA$(LEAKB)", "could not be found or run"},
		{"no such path", "LEAKA$(/LEAKB)", "API key"},
		{"failing command in a key", "LEAKA$(exit 3)", "exit status 3"},
		{"command", "$(echo login expired >&2; exit 3)", "exit status 3: login expired"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			pc := liveProvider(t, c, "mock")
			pc.APIKey = tc.key
			c.cfg.Config().Providers.Set("mock", pc)

			require.Error(t, c.refreshAPIKey("mock"))
			require.Empty(t, c.resolveAPIKey(pc))
			require.Equal(t, 2, strings.Count(logs.String(), tc.want), logs.String())
			require.NotContains(t, logs.String(), "LEAK")
		})
	}
}

// keyRenewalTest runs a subagent on a custom provider whose api_key is a
// command, against a server that refuses the first key.
type keyRenewalTest struct {
	coord             *coordinator
	env               fakeEnv
	sub               SessionAgent
	template          string
	keyFile, runsFile string

	mu    sync.Mutex
	seen  []string
	turns int
}

// newKeyRenewalTest accepts only the key want and answers any other with
// status. onRefused runs once, before
// the first refusal is sent, on the server's goroutine, so it must not use
// require.
func newKeyRenewalTest(t *testing.T, status int, want string, onRefused func(*keyRenewalTest)) *keyRenewalTest {
	t.Helper()
	const chunk = `{"id":"c","object":"chat.completion.chunk","created":0,"model":"mock-model","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}`

	env, dir := testEnv(t), t.TempDir()
	r := &keyRenewalTest{env: env, keyFile: filepath.Join(dir, "key"), runsFile: filepath.Join(dir, "runs")}
	require.NoError(t, os.WriteFile(r.keyFile, []byte("first"), 0o600))
	// The embedded shell reads a backslash as an escape.
	r.template = fmt.Sprintf("$(echo run >> '%s'; cat '%s')", filepath.ToSlash(r.runsFile), filepath.ToSlash(r.keyFile))

	var refused sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		auth := req.Header.Get("Authorization")
		body, _ := io.ReadAll(req.Body)
		// Title generation runs in its own goroutine and can land after the
		// subagent's retry, so only the subagent's requests are recorded.
		if !strings.Contains(string(body), "Generate a concise title") {
			r.mu.Lock()
			r.seen = append(r.seen, auth)
			r.mu.Unlock()
		}
		if auth != "Bearer "+want {
			refused.Do(func() { onRefused(r) })
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"token revoked","type":"authentication_error"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: "+chunk+"\n\n", `{"role":"assistant","content":"done"}`, "null")
		fmt.Fprintf(w, "data: "+chunk+"\n\n", `{}`, `"stop"`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)

	crushJSON := fmt.Sprintf(`{
  "options": {"disable_default_providers": true, "disable_provider_auto_update": true},
  "providers": {"mock": {"id": "mock", "name": "Mock", "type": "openai-compat",
    "base_url": %q, "api_key": %q,
    "models": [{"id": "mock-model", "name": "Mock", "context_window": 8192, "default_max_tokens": 128}]}},
  "models": {"large": {"provider": "mock", "model": "mock-model"},
             "small": {"provider": "mock", "model": "mock-model"}}
}`, srv.URL, r.template)
	require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "crush.json"), []byte(crushJSON), 0o644))
	cfg, err := config.Init(t.Context(), env.workingDir, "", false)
	require.NoError(t, err)
	cfg.SetupAgents()

	r.coord = &coordinator{
		mcp:         mcp.NewManager(cfg),
		cfg:         cfg,
		sessions:    env.sessions,
		messages:    env.messages,
		permissions: env.permissions,
		history:     env.history,
		filetracker: *env.filetracker,
		dispatched:  csync.NewMap[string, *dispatchedAgent](),
	}
	stopBackgroundOnCleanup(t, r.coord)
	p, err := loadPrompt(cfg, "task", prompt.WithWorkingDir(env.workingDir))
	require.NoError(t, err)
	r.sub, err = r.coord.buildAgent(t.Context(), &r.coord.readyWg, p, cfg.Config().Agents[config.AgentTask], true)
	require.NoError(t, err)
	require.NoError(t, r.coord.readyWg.Wait())
	return r
}

// run sends the subagent a prompt and requires it to answer.
func (r *keyRenewalTest) run(t *testing.T) {
	t.Helper()
	resp := r.turn(t)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, "done", strings.TrimSpace(resp.Content))
}

// turn sends the subagent a prompt in a session of its own.
func (r *keyRenewalTest) turn(t *testing.T) fantasy.ToolResponse {
	t.Helper()
	r.turns++
	parent, err := r.env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	resp, err := r.coord.runSubAgent(t.Context(), subAgentParams{
		Agent:          r.sub,
		SessionID:      parent.ID,
		AgentMessageID: "message",
		ToolCallID:     fmt.Sprintf("call-%d", r.turns),
		Prompt:         "go",
		SessionTitle:   "sub",
	})
	require.NoError(t, err)
	return resp
}

// requests returns the Authorization header of each subagent request.
func (r *keyRenewalTest) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

// keyRuns counts how often the key command has run.
func (r *keyRenewalTest) keyRuns(t *testing.T) int {
	t.Helper()
	runs, err := os.ReadFile(r.runsFile)
	assert.NoError(t, err)
	return strings.Count(string(runs), "run")
}

// A retry mid-turn uses a refreshed build of the model the turn started on,
// never the model the default has switched to since.
func TestTurnKeepsItsModelAcrossARebuild(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)

	started := c.mainModels().Large
	c.cfg.OverridePreferredModel(config.SelectedModelTypeLarge, config.SelectedModel{Provider: "other", Model: "other-model"})

	retry := started.latest()
	require.NotEqual(t, buildID(started.Model), buildID(retry), "a refreshed build of the same model is used")
	require.Equal(t, "mock-reasoner", retry.Model())
}
