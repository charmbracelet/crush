package agent

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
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
			r := newKeyRenewalTest(t, tc.renewed, func(r *keyRenewalTest) {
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
	r := newKeyRenewalTest(t, "entered", func(r *keyRenewalTest) {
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

// A key that cannot be resolved leaves the builds alone. It may be a literal
// key that only looks like a template, so it must not reach the log.
func TestFailedKeyRefreshKeepsBuildsAndHidesKey(t *testing.T) {
	c, _ := newOverrideTestCoordinator(t)
	before := c.mainModels().Large
	pc, ok := c.cfg.Config().Providers.Get("mock")
	require.True(t, ok)
	pc.APIKey = "literal-key${"
	c.cfg.Config().Providers.Set("mock", pc)

	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	require.Error(t, c.refreshAPIKey("mock"))
	require.Contains(t, logs.String(), "Failed to re-resolve API key")
	require.NotContains(t, logs.String(), "literal-key")
	require.Equal(t, buildID(before.Model), buildID(before.latest()))
}

// keyRenewalTest runs a subagent on a custom provider whose api_key is a
// command, against a server that refuses the first key.
type keyRenewalTest struct {
	coord             *coordinator
	env               fakeEnv
	sub               SessionAgent
	template          string
	keyFile, runsFile string

	mu   sync.Mutex
	seen []string
}

// newKeyRenewalTest accepts only the key want. onRefused runs once, before
// the first refusal is sent, on the server's goroutine, so it must not use
// require.
func newKeyRenewalTest(t *testing.T, want string, onRefused func(*keyRenewalTest)) *keyRenewalTest {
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
			w.WriteHeader(http.StatusUnauthorized)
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
	parent, err := r.env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	resp, err := r.coord.runSubAgent(t.Context(), subAgentParams{
		Agent:          r.sub,
		SessionID:      parent.ID,
		AgentMessageID: "message",
		ToolCallID:     "call",
		Prompt:         "go",
		SessionTitle:   "sub",
	})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, "done", strings.TrimSpace(resp.Content))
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
