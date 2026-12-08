package agent

import (
	"context"
	"encoding/json"
	"fmt"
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
	require.Equal(t, "other-model", entry.agent.Model().ModelCfg.Model)
	entry.stop("test done")
}

func TestBuildToolsAndCrushInfoUseSessionModel(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "pinned-session")
	require.NoError(t, err)
	require.NoError(t, c.SetSessionModel(ctx, sess.ID, config.SelectedModel{Provider: "other", Model: "other-model"}))

	agentCfg := c.cfg.Config().Agents[config.AgentCoder]
	sessionCtx := context.WithValue(ctx, tools.SessionIDContextKey, sess.ID)
	built, err := c.buildTools(sessionCtx, agentCfg, false)
	require.NoError(t, err)

	var bashTool, infoTool fantasy.AgentTool
	for _, tl := range built {
		switch tl.Info().Name {
		case tools.BashToolName:
			bashTool = tl
		case tools.CrushInfoToolName:
			infoTool = tl
		}
	}
	require.NotNil(t, bashTool)
	require.NotNil(t, infoTool)

	require.Contains(t, bashTool.Info().Description, "Assisted-by: Crush:other-model")
	require.NotContains(t, bashTool.Info().Description, "Assisted-by: Crush:mock-reasoner")

	infoResp, err := infoTool.Run(sessionCtx, fantasy.ToolCall{ID: "i1", Name: tools.CrushInfoToolName, Input: `{}`})
	require.NoError(t, err)
	require.Contains(t, infoResp.Content, "large = other-model (other)")
	require.NotContains(t, infoResp.Content, "large = mock-reasoner (mock)")
}
