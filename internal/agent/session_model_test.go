package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func sessionModelID(t *testing.T, c *coordinator, sessionID string) string {
	t.Helper()
	m, err := c.modelForSession(t.Context(), sessionID)
	require.NoError(t, err)
	return m.ModelCfg.Model
}

// buildID identifies a build by the address of its client.
func buildID(m fantasy.LanguageModel) string { return fmt.Sprintf("%p", m) }

func setDefaultLarge(t *testing.T, c *coordinator, sel config.SelectedModel) {
	t.Helper()
	c.cfg.Config().Models[config.SelectedModelTypeLarge] = sel
	require.NoError(t, c.rebuildModels(t.Context()))
}

// A session keeps the model it first ran on after the default changes, and
// a new session gets the new default.
func TestModelForSessionKeepsPinnedModelAcrossDefaultSwitch(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)

	require.Equal(t, "mock-reasoner", sessionModelID(t, c, "session-a"))
	setDefaultLarge(t, c, config.SelectedModel{Provider: "other", Model: "other-model"})

	require.Equal(t, "mock-reasoner", sessionModelID(t, c, "session-a"))
	require.Equal(t, "other-model", sessionModelID(t, c, "session-b"))
}

// A model picked in one session reaches only that session.
func TestSetSessionModelAppliesOnlyToThatSession(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)

	require.NoError(t, c.SetSessionModel(t.Context(), "session-a", config.SelectedModel{Provider: "mock", Model: "mock-thinker"}))

	require.Equal(t, "mock-thinker", sessionModelID(t, c, "session-a"))
	require.Equal(t, "mock-reasoner", sessionModelID(t, c, "session-b"))
}

// A session's titles and web pages follow its own pins, not the defaults.
func TestSessionSmallModelAppliesOnlyToThatSession(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	other := config.SelectedModel{Provider: "other", Model: "other-model"}
	require.NoError(t, c.SetSessionModel(t.Context(), "session-a", other))
	require.NoError(t, c.SetSessionSmallModel(t.Context(), "session-a", other))
	require.Error(t, c.SetSessionSmallModel(t.Context(), "session-a", config.SelectedModel{Provider: "mock", Model: "no-such-model"}))

	pinned, defaults := c.pinnedModels("session-a", false), c.pinnedModels("session-b", false)
	require.Equal(t, "other-model", pinned.Large.ModelCfg.Model)
	require.Equal(t, "other-model", pinned.Small.ModelCfg.Model)
	require.Equal(t, "other-model", c.smallOnlyModels("session-a").Large.ModelCfg.Model)
	require.Equal(t, "mock", defaults.Large.ModelCfg.Provider)
	require.Equal(t, "mock", defaults.Small.ModelCfg.Provider)
}

// A model that cannot serve is refused rather than pinned.
func TestSetSessionModelRejectsUnbuildableSelection(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)

	err := c.SetSessionModel(t.Context(), "session-a", config.SelectedModel{Provider: "mock", Model: "no-such-model"})
	require.ErrorContains(t, err, "no-such-model")
}

// Settings changed on the default, a reasoning effort say, stay out of a
// session already pinned to the same model; the session changes only when
// they are applied to it.
func TestSessionSettingsDoNotLeakAcrossSessions(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	effort := func(id string) string {
		m, err := c.modelForSession(t.Context(), id)
		require.NoError(t, err)
		return m.ModelCfg.ReasoningEffort
	}

	require.Equal(t, "low", effort("session-a"))
	high := config.SelectedModel{Provider: "mock", Model: "mock-reasoner", ReasoningEffort: "high"}
	setDefaultLarge(t, c, high)
	require.Equal(t, "low", effort("session-a"))

	require.NoError(t, c.SetSessionModel(t.Context(), "session-a", high))
	require.Equal(t, "high", effort("session-a"))
}

// Asking which model a session runs on does not pin it: until its first
// turn it follows the default.
func TestSessionModelDoesNotPin(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	model := func(id string) string {
		m, err := c.SessionModel(t.Context(), id)
		require.NoError(t, err)
		return m.ModelCfg.Model
	}

	require.Equal(t, "mock-reasoner", model("session-a"))
	setDefaultLarge(t, c, config.SelectedModel{Provider: "other", Model: "other-model"})
	require.Equal(t, "other-model", model("session-a"))

	require.NoError(t, c.SetSessionModel(t.Context(), "session-b", config.SelectedModel{Provider: "mock", Model: "mock-thinker"}))
	require.Equal(t, "mock-thinker", model("session-b"))
}

// A pinned session's build refreshes on a rebuild, and a retry mid-turn
// picks up the refreshed build.
func TestPinnedSessionModelServesLatestBuild(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	require.NoError(t, c.SetSessionModel(t.Context(), "s", config.SelectedModel{Provider: "other", Model: "other-model"}))

	started, err := c.modelForSession(t.Context(), "s")
	require.NoError(t, err)
	require.Equal(t, buildID(started.Model), buildID(started.latest()), "no rebuild without a refresh")
	require.NoError(t, c.rebuildModels(t.Context()))
	require.NotEqual(t, buildID(started.Model), buildID(started.latest()))
}

// Builds stay put while the config does, so a turn in one session doesn't
// rebuild every other session's model, and refresh once it is replaced.
func TestBuildsRefreshOnlyWhenConfigChanges(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	before, err := c.modelForSession(t.Context(), "s")
	require.NoError(t, err)
	after, err := c.modelForSession(t.Context(), "s")
	require.NoError(t, err)
	require.Equal(t, buildID(before.Model), buildID(after.Model))

	c.cfg.OverridePreferredModel(config.SelectedModelTypeSmall, config.SelectedModel{Provider: "mock", Model: "mock-thinker"})
	require.Equal(t, "mock-thinker", c.mainModels().Small.ModelCfg.Model)
	require.NotEqual(t, buildID(before.Model), buildID(before.latest()))
}

// A session that has replied resumes on the model of its last reply, and a
// pick made in it since outranks that reply.
func TestSessionResumesOnItsLastReplyModel(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "resumed")
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role:     message.Assistant,
		Parts:    []message.ContentPart{message.TextContent{Text: "hi"}},
		Model:    "other-model",
		Provider: "other",
	})
	require.NoError(t, err)

	m, err := c.SessionModel(ctx, sess.ID)
	require.NoError(t, err)
	require.Equal(t, "other-model", m.ModelCfg.Model)

	require.NoError(t, c.SetSessionModel(ctx, sess.ID, config.SelectedModel{Provider: "mock", Model: "mock-thinker"}))
	require.Equal(t, "mock-thinker", sessionModelID(t, c, sess.ID))
}

// A dispatch without a model override runs on the parent session's model.
func TestDispatchDefaultsToParentSessionModel(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t)
	ctx := t.Context()

	tool, err := c.agentDispatchTool(ctx, config.AgentCoder)
	require.NoError(t, err)

	parent, err := env.sessions.Create(ctx, "parent")
	require.NoError(t, err)
	require.NoError(t, c.SetSessionModel(ctx, parent.ID, config.SelectedModel{Provider: "other", Model: "other-model"}))

	assistant, err := env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: "dispatching"}},
	})
	require.NoError(t, err)
	callCtx := context.WithValue(ctx, tools.SessionIDContextKey, parent.ID)
	callCtx = context.WithValue(callCtx, tools.MessageIDContextKey, assistant.ID)
	resp, err := tool.Run(callCtx, fantasy.ToolCall{ID: "c1", Name: AgentDispatchToolName, Input: `{"prompt":"do","label":"pinned"}`})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)

	var meta AgentDispatchResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.Empty(t, meta.Model, "an inherited model is not recorded as an override")
	entry, ok := c.dispatched.Get(dispatchKey(parent.ID, meta.Label))
	require.True(t, ok)
	t.Cleanup(func() { entry.stop("test done") })
	require.Equal(t, "other-model", entry.agent.Model().ModelCfg.Model)
	// The subagent runs on the pin, so its bash trailer names it.
	bash := bashToolOf(t, entry.agent)
	require.NotNil(t, bash)
	require.Contains(t, bash.Info().Description, "Assisted-by: Crush:other-model")

	// An explicit override outranks both the pin and the global default.
	assistant, err = env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: "overriding"}},
	})
	require.NoError(t, err)
	callCtx = context.WithValue(ctx, tools.SessionIDContextKey, parent.ID)
	callCtx = context.WithValue(callCtx, tools.MessageIDContextKey, assistant.ID)
	resp, err = tool.Run(callCtx, fantasy.ToolCall{ID: "c2", Name: AgentDispatchToolName, Input: `{"prompt":"do","label":"overridden","model":"mock-model","provider":"mock"}`})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	meta = AgentDispatchResponseMetadata{}
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	entry, ok = c.dispatched.Get(dispatchKey(parent.ID, meta.Label))
	require.True(t, ok)
	t.Cleanup(func() { entry.stop("test done") })
	bash = bashToolOf(t, entry.agent)
	require.NotNil(t, bash)
	require.Contains(t, bash.Info().Description, "Assisted-by: Crush:mock-model")
}

func TestBashTrailerFollowsPinnedSessionModel(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "pinned-session")
	require.NoError(t, err)
	require.NoError(t, c.SetSessionModel(ctx, sess.ID, config.SelectedModel{Provider: "other", Model: "other-model"}))

	desc := sessionBashDescription(t, c, ctx, sess.ID)
	require.Contains(t, desc, "Assisted-by: Crush:other-model")
	require.NotContains(t, desc, "Assisted-by: Crush:mock-reasoner")
}

func TestBashTrailerFollowsGlobalModelWhenUnpinned(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "fresh-session")
	require.NoError(t, err)

	desc := sessionBashDescription(t, c, ctx, sess.ID)
	require.Contains(t, desc, "Assisted-by: Crush:mock-reasoner")
}

// A resumed session follows its last reply's model.
func TestBashTrailerFollowsResumedLastReplyModel(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "resumed-session")
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role:     message.Assistant,
		Parts:    []message.ContentPart{message.TextContent{Text: "answered"}},
		Model:    "other-model",
		Provider: "other",
	})
	require.NoError(t, err)

	desc := sessionBashDescription(t, c, ctx, sess.ID)
	require.Contains(t, desc, "Assisted-by: Crush:other-model")
	require.NotContains(t, desc, "Assisted-by: Crush:mock-reasoner")
}

// sessionBashDescription builds the coder's tools from the session's
// current model and returns the bash tool's description.
func sessionBashDescription(t *testing.T, c *coordinator, ctx context.Context, sessionID string) string {
	t.Helper()
	model, err := c.modelForSession(ctx, sessionID)
	require.NoError(t, err)
	agentCfg := c.cfg.Config().Agents[config.AgentCoder]
	built, err := c.buildTools(ctx, agentCfg, false, model)
	require.NoError(t, err)
	for _, tl := range built {
		if tl.Info().Name == tools.BashToolName {
			return tl.Info().Description
		}
	}
	t.Fatal("bash tool not built")
	return ""
}

func TestTaskAgentToolsUseSubAgentModel(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)

	agents, err := c.taskAgents(t.Context(), false)
	require.NoError(t, err)
	bash := bashToolOf(t, agents[accessWrite])
	require.NotNil(t, bash)
	require.Contains(t, bash.Info().Description, "Assisted-by: Crush:mock-reasoner")
}

// A run publishes its call model, which crush_info reads per call.
func TestRunPublishesCallModelToToolContext(t *testing.T) {
	t.Parallel()
	env := testEnv(t)

	var mu sync.Mutex
	var seen config.SelectedModel
	probe := fantasy.NewAgentTool("probe", "Record the run model.", func(ctx context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		seen = tools.GetRunModelFromContext(ctx)
		return fantasy.NewTextResponse("ok"), nil
	})

	// The agent's static models carry no selection, so only the call's
	// model can satisfy the assertion below.
	large := &probeToolModel{text: "done"}
	agent := testSessionAgent(env, large, &finishStreamModel{text: "title"}, "system", probe)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = agent.Run(t.Context(), SessionAgentCall{
		SessionID: sess.ID,
		Prompt:    "Run the probe.",
		Model: Model{
			Model:    large,
			ModelCfg: config.SelectedModel{Provider: "other", Model: "other-model"},
		},
	})
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, config.SelectedModel{Provider: "other", Model: "other-model"}, seen)
}

// probeToolModel calls the probe tool once, then finishes.
type probeToolModel struct {
	finishStreamModel
	called bool
}

func (m *probeToolModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	if m.called {
		return m.finishStreamModel.Stream(ctx, call)
	}
	m.called = true
	return func(yield func(fantasy.StreamPart) bool) {
		if !yield(fantasy.StreamPart{
			Type:          fantasy.StreamPartTypeToolCall,
			ID:            "call-1",
			ToolCallName:  "probe",
			ToolCallInput: "{}",
		}) {
			return
		}
		yield(fantasy.StreamPart{
			Type:         fantasy.StreamPartTypeFinish,
			FinishReason: fantasy.FinishReasonToolCalls,
			Usage:        fantasy.Usage{InputTokens: 100, OutputTokens: 10},
		})
	}, nil
}

// bashToolOf returns an agent's bash tool, whose description carries the
// attribution trailer.
func bashToolOf(t *testing.T, a SessionAgent) fantasy.AgentTool {
	t.Helper()
	sa, ok := a.(*sessionAgent)
	require.True(t, ok, "agent is %T", a)
	for _, tl := range sa.tools.Copy() {
		if tl.Info().Name == tools.BashToolName {
			return tl
		}
	}
	return nil
}
