package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// overrideTestConfig is a hermetic config with two providers: mock carries a
// plain model, one with effort levels, and one that only toggles thinking;
// other carries one model of its own.
const overrideTestConfig = `{
  "options": {"disable_default_providers": true, "disable_provider_auto_update": true},
  "providers": {
    "mock": {"id": "mock", "name": "Mock", "type": "openai",
      "base_url": "http://127.0.0.1:9/v1", "api_key": "test-key",
      "models": [
        {"id": "mock-model", "name": "Mock", "context_window": 8192, "default_max_tokens": 128},
        {"id": "mock-reasoner", "name": "Mock Reasoner", "context_window": 8192, "default_max_tokens": 128,
         "can_reason": true, "reasoning_levels": ["low", "high"], "default_reasoning_effort": "low"},
        {"id": "mock-thinker", "name": "Mock Thinker", "context_window": 8192, "default_max_tokens": 128, "can_reason": true}
      ]},
    "other": {"id": "other", "name": "Other", "type": "openai",
      "base_url": "http://127.0.0.1:9/v1", "api_key": "test-key",
      "models": [
        {"id": "other-model", "name": "Other", "context_window": 8192, "default_max_tokens": 128},
        {"id": "org/nested-model", "name": "Nested", "context_window": 8192, "default_max_tokens": 128,
         "can_reason": true, "reasoning_levels": ["low", "high"]}
      ]}
  },
  "models": {"large": {"provider": "mock", "model": "mock-reasoner"},
             "small": {"provider": "mock", "model": "mock-model"}}
}`

// newOverrideTestCoordinator returns a coordinator wired the way the
// readiness tests wire one, against overrideTestConfig, with its shared
// models already built. The parent model is the large one.
func newOverrideTestCoordinator(t *testing.T, allowed ...string) (*coordinator, fakeEnv) {
	t.Helper()
	env := testEnv(t)
	configJSON := overrideTestConfig
	if len(allowed) != 0 {
		configJSON = strings.Replace(configJSON, `"options": {`, `"options": {"subagent_models": `+mustJSON(t, allowed)+`,`, 1)
	}
	require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "crush.json"), []byte(configJSON), 0o644))

	cfg, err := config.Init(t.Context(), env.workingDir, "", false)
	require.NoError(t, err)
	cfg.SetupAgents()

	c := &coordinator{
		cfg:         cfg,
		sessions:    env.sessions,
		messages:    env.messages,
		permissions: env.permissions,
		history:     env.history,
		filetracker: *env.filetracker,
		dispatched:  csync.NewMap[string, *dispatchedAgent](),
	}
	require.NoError(t, c.rebuildModels(context.Background()))
	return c, env
}

func TestDispatchAndSendModelAllowlist(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t, "other/missing-model", "other/org/nested-model", "mock/mock-model")
	ctx := t.Context()
	dispatch, err := c.agentDispatchTool(ctx, config.AgentCoder)
	require.NoError(t, err)
	send := c.agentSendTool()

	catalog := dispatchModelCatalog(c.cfg.Config())
	require.Contains(t, catalog, "org/nested-model")
	require.Contains(t, catalog, "mock-model")
	require.NotContains(t, catalog, "missing-model")
	require.NotContains(t, catalog, "mock-reasoner")
	require.NotContains(t, catalog, "other-model")
	require.Equal(t, "mock/mock-reasoner", modelDisplayName(c.mainModels().Large))
	require.Equal(t, "mock/mock-model", modelDisplayName(c.smallOnlyModels().Large))

	parent, err := env.sessions.Create(ctx, "parent")
	require.NoError(t, err)
	assistant, err := env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: "dispatching"}},
	})
	require.NoError(t, err)
	ctx = context.WithValue(ctx, tools.SessionIDContextKey, parent.ID)
	ctx = context.WithValue(ctx, tools.MessageIDContextKey, assistant.ID)
	callDispatch := func(id, extra string) fantasy.ToolResponse {
		resp, err := dispatch.Run(ctx, fantasy.ToolCall{ID: id, Name: AgentDispatchToolName, Input: `{"prompt":"do","label":"allowed"` + extra + `}`})
		require.NoError(t, err)
		return resp
	}
	refused := callDispatch("d0", `,"model":"mock-reasoner"`)
	require.True(t, refused.IsError)
	require.Contains(t, refused.Content, `subagent model "mock/mock-reasoner" is not allowed`)
	require.Contains(t, refused.Content, "other/org/nested-model, mock/mock-model")

	checkDispatch := func(id, extra string) *dispatchedAgent {
		resp := callDispatch(id, extra)
		require.False(t, resp.IsError, resp.Content)
		var meta AgentDispatchResponseMetadata
		require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
		entry, ok := c.dispatched.Get(dispatchKey(parent.ID, meta.Label))
		require.True(t, ok)
		require.Equal(t, "other/org/nested-model", modelDisplayName(entry.runner().Model()))
		entry.stop("test done")
		require.True(t, entry.awaitSettled(10*time.Second))
		return entry
	}
	entry := checkDispatch("d1", "")
	require.Equal(t, "high", checkDispatch("d2", `,"reasoning":"high"`).runner().Model().ModelCfg.ReasoningEffort)
	checkDispatch("d3", `,"model":"org/nested-model","provider":"other"`)

	callSend := func(extra string) fantasy.ToolResponse {
		resp, err := send.Run(ctx, fantasy.ToolCall{ID: "s1", Name: AgentSendToolName, Input: `{"message":"continue","label":"` + entry.Label + `"` + extra + `}`})
		require.NoError(t, err)
		return resp
	}
	refused = callSend(`,"model":"other-model","provider":"other"`)
	require.True(t, refused.IsError)
	require.Contains(t, refused.Content, `subagent model "other/other-model" is not allowed`)
	require.Contains(t, refused.Content, "other/org/nested-model, mock/mock-model")
	require.Equal(t, "other/org/nested-model", modelDisplayName(entry.runner().Model()))

	resp := callSend(`,"model":"mock-model"`)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, "mock/mock-model", modelDisplayName(entry.runner().Model()))
	entry.stop("test done")
	require.True(t, entry.awaitSettled(10*time.Second))
}

func TestAgentSendAllowlistRefusesHistoricalModel(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t, "mock/mock-model")
	ctx := t.Context()
	parent, err := env.sessions.Create(ctx, "parent")
	require.NoError(t, err)
	assistant, err := env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			dispatchOverrideCall(t, "old", "old", "", "other-model", "other"),
		},
	})
	require.NoError(t, err)
	childID := env.sessions.CreateAgentToolSessionID(assistant.ID, "old")
	_, err = env.sessions.CreateTaskSession(ctx, childID, parent.ID, "old task")
	require.NoError(t, err)
	ctx = context.WithValue(ctx, tools.SessionIDContextKey, parent.ID)
	send := c.agentSendTool()
	input := fantasy.ToolCall{ID: "s1", Name: AgentSendToolName, Input: `{"message":"continue","label":"old"}`}

	// An existing runner cannot be reopened on a now-disallowed model.
	runner, refusal := c.overrideTaskAgent(ctx, accessRead, config.SelectedModel{Provider: "other", Model: "other-model"})
	require.Empty(t, refusal)
	key := dispatchKey(parent.ID, "old")
	c.dispatched.Set(key, newDispatchedAgent("old", accessRead, childID, parent.ID, runner))
	resp, err := send.Run(ctx, input)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "allowed models: mock/mock-model")

	// A restart must instead refuse when it resolves the transcript's override.
	c.dispatched.Del(key)
	resp, err = send.Run(ctx, input)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, `subagent model "other/other-model" is not allowed`)
	require.Contains(t, resp.Content, "allowed models: mock/mock-model")
}

func TestDispatchAllowlistWithoutAvailableModel(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t, "other/missing", "unconfigured/org/nested")
	require.Empty(t, dispatchModelCatalog(c.cfg.Config()))
	for _, params := range []AgentDispatchParams{{}, {Reasoning: "high"}} {
		agent, _, _, refusal := c.overrideDispatchAgent(t.Context(), accessRead, params, "parent-session")
		require.Nil(t, agent)
		require.Contains(t, refusal, "no allowed subagent model is available")
		require.Contains(t, refusal, "other/missing, unconfigured/org/nested")
	}

	legacy, err := c.agentTool(t.Context(), config.AgentCoder)
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, "parent-session")
	ctx = context.WithValue(ctx, tools.MessageIDContextKey, "parent-message")
	resp, err := legacy.Run(ctx, fantasy.ToolCall{ID: "legacy", Name: AgentToolName, Input: `{"prompt":"do"}`})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "no allowed subagent model is available")
	require.Contains(t, resp.Content, "other/missing, unconfigured/org/nested")
}

func TestResolveModelOverride(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	parent := c.mainModels().Large

	tests := []struct {
		name    string
		params  AgentDispatchParams
		parent  Model
		wantOK  bool
		wantSel config.SelectedModel
		// wantDynamic expects the subagent default model's selection with
		// the override applied, rather than a fixed selection.
		wantDynamic bool
		refusal     string
	}{
		{
			name:   "no override requested",
			params: AgentDispatchParams{},
			wantOK: false,
		},
		{
			name:    "provider without model is refused",
			params:  AgentDispatchParams{Provider: "mock"},
			refusal: "provider is given without model",
		},
		{
			name:    "model only inherits the parent provider",
			params:  AgentDispatchParams{Model: "mock-model"},
			parent:  parent,
			wantOK:  true,
			wantSel: config.SelectedModel{Provider: "mock", Model: "mock-model"},
		},
		{
			name:    "model only with no parent model is refused",
			params:  AgentDispatchParams{Model: "mock-model"},
			refusal: "no model to take a provider from",
		},
		{
			name:    "model and provider are explicit",
			params:  AgentDispatchParams{Model: "other-model", Provider: "other"},
			wantOK:  true,
			wantSel: config.SelectedModel{Provider: "other", Model: "other-model"},
		},
		{
			name:    "unknown provider is refused",
			params:  AgentDispatchParams{Model: "m", Provider: "nope"},
			refusal: `provider "nope" is not available; use one of: mock, other`,
		},
		{
			name:    "unknown model is refused",
			params:  AgentDispatchParams{Model: "gone-model", Provider: "mock"},
			refusal: `model "gone-model" is not available from provider "mock"`,
		},
		{
			name:    "unsupported reasoning level is refused",
			params:  AgentDispatchParams{Model: "mock-reasoner", Reasoning: "medium"},
			parent:  parent,
			refusal: `model "mock-reasoner" takes reasoning low, high`,
		},
		{
			name:    "supported reasoning level is applied",
			params:  AgentDispatchParams{Model: "mock-reasoner", Reasoning: "high"},
			parent:  parent,
			wantOK:  true,
			wantSel: config.SelectedModel{Provider: "mock", Model: "mock-reasoner", ReasoningEffort: "high"},
		},
		{
			name:    "reasoning on a model that cannot reason is refused",
			params:  AgentDispatchParams{Model: "mock-model", Reasoning: "on"},
			parent:  parent,
			refusal: `model "mock-model" does not support reasoning`,
		},
		{
			name:    "on for a model that only toggles thinking turns it on",
			params:  AgentDispatchParams{Model: "mock-thinker", Reasoning: "on"},
			parent:  parent,
			wantOK:  true,
			wantSel: config.SelectedModel{Provider: "mock", Model: "mock-thinker", Think: true},
		},
		{
			name:    "an effort level for a model that only toggles is refused",
			params:  AgentDispatchParams{Model: "mock-thinker", Reasoning: "high"},
			parent:  parent,
			refusal: `model "mock-thinker" takes reasoning on, off`,
		},
		{
			name:    "on for a model with effort levels is refused",
			params:  AgentDispatchParams{Model: "mock-reasoner", Reasoning: "on"},
			parent:  parent,
			refusal: `model "mock-reasoner" takes reasoning low, high`,
		},
		{
			name:    "off for a model that only toggles thinking turns it off",
			params:  AgentDispatchParams{Model: "mock-thinker", Reasoning: "off"},
			parent:  parent,
			wantOK:  true,
			wantSel: config.SelectedModel{Provider: "mock", Model: "mock-thinker"},
		},
		{
			name:        "reasoning settings alone ride the subagent default model",
			params:      AgentDispatchParams{Reasoning: "high"},
			wantOK:      true,
			wantDynamic: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sel, ok, refusal := c.resolveModelOverride(tt.params, tt.parent)
			if tt.refusal != "" {
				require.NotEmpty(t, refusal)
				require.Contains(t, refusal, tt.refusal)
				return
			}
			require.Empty(t, refusal)
			require.Equal(t, tt.wantOK, ok)
			if !tt.wantOK {
				return
			}
			if tt.wantDynamic {
				// The sub-default case keeps the default model's other settings.
				want := c.subAgentModels().Large.ModelCfg
				want.ReasoningEffort = "high"
				require.Equal(t, want, sel)
				return
			}
			require.Equal(t, tt.wantSel, sel)
		})
	}
}

// Reasoning settings alone ride the subagent's default model, so they are
// refused when that model cannot reason.
func TestResolveModelOverrideRidesNonReasoningSubDefault(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)

	c.cfg.OverridePreferredModel(config.SelectedModelTypeLarge, c.subAgentModels().Small.ModelCfg)

	_, ok, refusal := c.resolveModelOverride(AgentDispatchParams{Reasoning: "on"}, Model{})
	require.True(t, ok)
	require.Contains(t, refusal, "does not support reasoning")
}

func TestOverrideDispatchAgent(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	ctx := t.Context()
	const parent = "parent-session"

	agents, err := c.taskAgents(ctx, false)
	require.NoError(t, err)
	require.Len(t, agents, 2, "the read and write variants are built")

	agent, sel, ok, refusal := c.overrideDispatchAgent(ctx, accessRead, AgentDispatchParams{
		Model:    "other-model",
		Provider: "other",
	}, parent)
	require.Empty(t, refusal)
	require.True(t, ok)
	require.Equal(t, config.SelectedModel{Provider: "other", Model: "other-model"}, sel)
	require.NotNil(t, agent)
	require.Equal(t, "other-model", agent.Model().ModelCfg.Model)
	require.Equal(t, "other", agent.Model().ModelCfg.Provider)

	// The override model is shared, so a second dispatch on the same
	// selection reuses the build instead of rebuilding the provider.
	builds := len(c.builds)
	_, _, _, refusal = c.overrideDispatchAgent(ctx, accessRead, AgentDispatchParams{
		Model:    "other-model",
		Provider: "other",
	}, parent)
	require.Empty(t, refusal)
	require.Len(t, c.builds, builds)

	// Without an override a parent on the default keeps the shared agent.
	agent, _, ok, refusal = c.overrideDispatchAgent(ctx, accessRead, AgentDispatchParams{}, parent)
	require.Empty(t, refusal)
	require.False(t, ok)
	require.Nil(t, agent)

	_, _, _, refusal = c.overrideDispatchAgent(ctx, accessRead, AgentDispatchParams{
		Provider: "other",
	}, parent)
	require.Contains(t, refusal, "provider is given without model")
}

// A rebuild of the shared models reaches an override on its next use.
func TestOverrideModelRefreshedOnRebuild(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	ctx := t.Context()

	sel := config.SelectedModel{Provider: "other", Model: "other-model"}
	current := func() Model {
		m, err := c.selectionModel(sel, true)
		require.NoError(t, err)
		return m
	}
	first := current()
	require.Equal(t, "other-model", first.ModelCfg.Model)
	require.Equal(t, fmt.Sprintf("%p", first.Model), fmt.Sprintf("%p", current().Model), "no rebuild without a refresh")

	require.NoError(t, c.rebuildModels(ctx))
	second := current()
	require.Equal(t, "other-model", second.ModelCfg.Model)
	require.NotEqual(t, fmt.Sprintf("%p", first.Model), fmt.Sprintf("%p", second.Model),
		"a rebuild must produce a fresh build, not the pre-rebuild one")
}

// A selection that fails to build is not cached.
func TestOverrideModelFailureIsNotCached(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)

	builds := len(c.builds)
	_, err := c.selectionModel(config.SelectedModel{Provider: "nope", Model: "x"}, true)
	require.Error(t, err)
	require.Len(t, c.builds, builds)
}

func dispatchOverrideCall(t *testing.T, id, label, access, model, provider string) message.ToolCall {
	t.Helper()
	input, err := json.Marshal(AgentDispatchParams{
		Prompt:   "do " + label,
		Label:    label,
		Access:   access,
		Model:    model,
		Provider: provider,
	})
	require.NoError(t, err)
	return message.ToolCall{ID: id, Name: AgentDispatchToolName, Input: string(input), Finished: true}
}

func TestDispatchHistoryRecordsModelOverride(t *testing.T) {
	t.Parallel()

	// The c1 dispatch asked for a model only; its result carries the
	// provider that was resolved for it.
	startedMeta, err := json.Marshal(AgentDispatchResponseMetadata{
		Label:    "a",
		Model:    "other-model",
		Provider: "mock",
	})
	require.NoError(t, err)

	msgs := []message.Message{
		{ID: "m1", Role: message.Assistant, Parts: []message.ContentPart{
			dispatchOverrideCall(t, "c1", "a", "", "other-model", ""),
			dispatchCall(t, "c2", "b", ""),
		}},
		{ID: "t1", Role: message.Tool, Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "c1", Name: AgentDispatchToolName, Content: "started", Metadata: string(startedMeta)},
			message.ToolResult{ToolCallID: "c2", Name: AgentDispatchToolName, Content: "started"},
		}},
	}

	records := dispatchHistory(msgs)
	a := records.byLabel["a"]
	require.Equal(t, "other-model", a.Model)
	require.Equal(t, "mock", a.Provider, "the resolved provider is recorded, not re-derived")
	b := records.byLabel["b"]
	require.Empty(t, b.Model)
	require.Empty(t, b.Provider)
	require.Empty(t, b.Reasoning)
}

func TestDispatchToolRunsOverrideModel(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t)
	ctx := t.Context()

	// The parent session's model gives a model-only override a provider.
	tool, err := c.agentDispatchTool(ctx, config.AgentCoder)
	require.NoError(t, err)

	parent, err := env.sessions.Create(ctx, "parent")
	require.NoError(t, err)

	newCall := func(id, input string) (context.Context, fantasy.ToolCall) {
		assistant, err := env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
			Role:  message.Assistant,
			Parts: []message.ContentPart{message.TextContent{Text: "dispatching"}},
		})
		require.NoError(t, err)
		callCtx := context.WithValue(ctx, tools.SessionIDContextKey, parent.ID)
		callCtx = context.WithValue(callCtx, tools.MessageIDContextKey, assistant.ID)
		return callCtx, fantasy.ToolCall{ID: id, Name: AgentDispatchToolName, Input: input}
	}

	// A refused override leaves the label free for a retry.
	callCtx, call := newCall("c1", `{"prompt":"do","label":"ov","provider":"other"}`)
	resp, err := tool.Run(callCtx, call)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "provider is given without model")

	callCtx, call = newCall("c2", `{"prompt":"do","label":"ov","model":"gone-model"}`)
	resp, err = tool.Run(callCtx, call)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, `model "gone-model" is not available from provider "mock"`)

	callCtx, call = newCall("c3", `{"prompt":"do","label":"ov","model":"mock-model"}`)
	resp, err = tool.Run(callCtx, call)
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)

	// The result records the resolved override, so a restart rehydrates on
	// the provider the dispatch actually used.
	var meta AgentDispatchResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	ovName := meta.Label
	require.True(t, strings.HasSuffix(ovName, "-ov"), "a dispatch is given a first name: %s", ovName)
	require.Equal(t, "mock-model", meta.Model)
	require.Equal(t, "mock", meta.Provider, "a model-only dispatch records the inherited provider")
	require.Empty(t, meta.Reasoning)

	callCtx, call = newCall("c4", `{"prompt":"do","label":"thunk","reasoning":"high"}`)
	resp, err = tool.Run(callCtx, call)
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	meta = AgentDispatchResponseMetadata{}
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	thunkName := meta.Label
	require.NotEqual(t, strings.Split(ovName, "-")[0], strings.Split(thunkName, "-")[0], "two dispatches in a row get different names")
	require.Empty(t, meta.Model, "reasoning alone records no model, so a resume rides the default")
	require.Equal(t, "high", meta.Reasoning, "only the settings the call asked for are recorded")
	entry, ok := c.dispatched.Get(dispatchKey(parent.ID, thunkName))
	require.True(t, ok)
	require.Equal(t, "high", entry.agent.Model().ModelCfg.ReasoningEffort)
	entry.stop("test done")
	require.True(t, entry.awaitSettled(10*time.Second))

	entry, ok = c.dispatched.Get(dispatchKey(parent.ID, ovName))
	require.True(t, ok)
	require.Equal(t, "mock-model", entry.agent.Model().ModelCfg.Model)
	require.Equal(t, "mock", entry.agent.Model().ModelCfg.Provider)

	entry.stop("test done")
	require.True(t, entry.awaitSettled(10*time.Second))
}

func TestRehydrateDispatchRestoresModelOverride(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t)
	ctx := t.Context()

	parent, err := env.sessions.Create(ctx, "parent")
	require.NoError(t, err)

	// c3 asked for a model only; its recorded result carries the provider
	// the dispatch resolved, so rehydration needs no current parent model.
	monoMeta, err := json.Marshal(AgentDispatchResponseMetadata{
		Label:    "mono",
		Model:    "mock-model",
		Provider: "mock",
	})
	require.NoError(t, err)

	assistant, err := env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			dispatchOverrideCall(t, "c1", "ov", "", "other-model", "other"),
			dispatchOverrideCall(t, "c2", "gone", "", "gone-model", "other"),
			dispatchOverrideCall(t, "c3", "mono", "", "mock-model", ""),
		},
	})
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role: message.Tool,
		Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "c1", Name: AgentDispatchToolName, Content: "started"},
			message.ToolResult{ToolCallID: "c3", Name: AgentDispatchToolName, Content: "started", Metadata: string(monoMeta)},
		},
	})
	require.NoError(t, err)

	// c4 "crash" was a model-only dispatch whose result never landed; the
	// child transcript records what it ran on. c5 "orphan" never got a
	// result or a first turn, so only the parent the session has now can
	// supply the provider. c6 "thunk" gave reasoning settings only, so it
	// rides the default selection rather than an explicit model.
	thunkInput, err := json.Marshal(AgentDispatchParams{Prompt: "do thunk", Label: "thunk", Reasoning: "high"})
	require.NoError(t, err)
	thunkMeta, err := json.Marshal(AgentDispatchResponseMetadata{Label: "thunk", Reasoning: "high"})
	require.NoError(t, err)

	firstAssistant := assistant
	assistant, err = env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			dispatchOverrideCall(t, "c4", "crash", "", "mock-model", ""),
			dispatchOverrideCall(t, "c5", "orphan", "", "other-model", ""),
			message.ToolCall{ID: "c6", Name: AgentDispatchToolName, Input: string(thunkInput), Finished: true},
		},
	})
	require.NoError(t, err)

	for _, callID := range []string{"c1", "c2", "c3"} {
		childID := env.sessions.CreateAgentToolSessionID(firstAssistant.ID, callID)
		_, err := env.sessions.CreateTaskSession(ctx, childID, parent.ID, "Subagent")
		require.NoError(t, err)
	}
	for _, callID := range []string{"c4", "c5", "c6"} {
		childID := env.sessions.CreateAgentToolSessionID(assistant.ID, callID)
		_, err := env.sessions.CreateTaskSession(ctx, childID, parent.ID, "Subagent")
		require.NoError(t, err)
	}
	_, err = env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role: message.Tool,
		Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "c6", Name: AgentDispatchToolName, Content: "started", Metadata: string(thunkMeta)},
		},
	})
	require.NoError(t, err)

	crashChild := env.sessions.CreateAgentToolSessionID(assistant.ID, "c4")
	_, err = env.messages.Create(ctx, crashChild, message.CreateMessageParams{
		Role:     message.Assistant,
		Parts:    []message.ContentPart{message.TextContent{Text: "working"}},
		Model:    "mock-model",
		Provider: "mock",
	})
	require.NoError(t, err)

	entry, err := c.rehydrateDispatch(ctx, parent.ID, "ov")
	require.NoError(t, err)
	require.Equal(t, "other-model", entry.agent.Model().ModelCfg.Model)
	require.Equal(t, "other", entry.agent.Model().ModelCfg.Provider)

	// A reasoning override rides the session's selection, keeping its
	// configured settings, instead of rebuilding a bare selection from the
	// recorded model.
	entry, err = c.rehydrateDispatch(ctx, parent.ID, "thunk")
	require.NoError(t, err)
	want := c.subAgentModels().Large.ModelCfg
	want.ReasoningEffort = "high"
	require.Equal(t, want, entry.agent.Model().ModelCfg, "a reasoning override keeps the default selection's settings")

	// The parent session runs on "other" by now, so a parent fallback would
	// resolve "crash" onto the wrong provider and fail.
	require.NoError(t, c.SetSessionModel(ctx, parent.ID, config.SelectedModel{Provider: "other", Model: "other-model"}))

	// The metadata records the resolved provider, so the parent running on
	// "other" by now does not matter.
	entry, err = c.rehydrateDispatch(ctx, parent.ID, "mono")
	require.NoError(t, err)
	require.Equal(t, "mock-model", entry.agent.Model().ModelCfg.Model)
	require.Equal(t, "mock", entry.agent.Model().ModelCfg.Provider)

	// A dispatch whose result never landed recovers the model and provider
	// its child session actually ran on, not the provider the parent has
	// now.
	entry, err = c.rehydrateDispatch(ctx, parent.ID, "crash")
	require.NoError(t, err)
	require.Equal(t, "mock-model", entry.agent.Model().ModelCfg.Model)
	require.Equal(t, "mock", entry.agent.Model().ModelCfg.Provider)

	// A dispatch that never ran a turn falls back to the parent's provider.
	entry, err = c.rehydrateDispatch(ctx, parent.ID, "orphan")
	require.NoError(t, err)
	require.Equal(t, "other-model", entry.agent.Model().ModelCfg.Model)
	require.Equal(t, "other", entry.agent.Model().ModelCfg.Provider)

	// A dispatch whose model no longer resolves is not silently resumed on
	// the session default.
	_, err = c.rehydrateDispatch(ctx, parent.ID, "gone")
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot be resumed")
}

// listFailingMessages fails every session listing except the parent's, to
// simulate a transient read failure while a child transcript is consulted.
type listFailingMessages struct {
	message.Service
	except string
}

func (f listFailingMessages) List(ctx context.Context, sessionID string) ([]message.Message, error) {
	if sessionID != f.except {
		return nil, errors.New("transient read failure")
	}
	return f.Service.List(ctx, sessionID)
}

// A failing transcript read must not be mistaken for a child that never
// ran, which would let rehydration fall back to the wrong provider.
func TestRehydrateDispatchPropagatesTranscriptReadError(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t)
	ctx := t.Context()

	parent, err := env.sessions.Create(ctx, "parent")
	require.NoError(t, err)

	assistant, err := env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			dispatchOverrideCall(t, "c1", "ov", "", "other-model", ""),
		},
	})
	require.NoError(t, err)
	childID := env.sessions.CreateAgentToolSessionID(assistant.ID, "c1")
	_, err = env.sessions.CreateTaskSession(ctx, childID, parent.ID, "Subagent")
	require.NoError(t, err)

	c.messages = listFailingMessages{Service: env.messages, except: parent.ID}
	_, err = c.rehydrateDispatch(ctx, parent.ID, "ov")
	require.Error(t, err)
	require.Contains(t, err.Error(), "transient read failure")
}

// A disabled provider is refused even when the model it names exists, and
// it drops out of the catalog the tool description lists.
func TestModelOverrideSkipsDisabledProvider(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	cfg := c.cfg.Config()

	other, ok := cfg.Providers.Get("other")
	require.True(t, ok)
	other.Disable = true
	cfg.Providers.Set("other", other)

	_, _, refusal := c.resolveModelOverride(AgentDispatchParams{Model: "other-model", Provider: "other"}, Model{})
	require.Equal(t, `provider "other" is not available; use one of: mock`, refusal)

	catalog := dispatchModelCatalog(cfg)
	require.NotContains(t, catalog, "other")
	require.Contains(t, catalog, "- `mock`: mock-model, mock-reasoner [low|high], mock-thinker [on|off]")
}

// The catalog lists every usable provider in a
// stable order, and is what an unknown model's refusal points back to.
func TestDispatchModelCatalog(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	cfg := c.cfg.Config()

	catalog := dispatchModelCatalog(cfg)
	require.Equal(t, "\n\nModels available to `model`, by `provider`:\n"+
		"\n- `mock`: mock-model, mock-reasoner [low|high], mock-thinker [on|off]"+
		"\n- `other`: other-model, org/nested-model [low|high]", catalog)

	_, _, refusal := c.resolveModelOverride(AgentDispatchParams{Model: "gone-model", Provider: "mock"}, Model{})
	require.Equal(t, `model "gone-model" is not available from provider "mock"; use one of: mock-model, mock-reasoner [low|high], mock-thinker [on|off]`, refusal)
}

// Nothing usable means no catalog at all, rather than an empty heading.
func TestDispatchModelCatalogEmpty(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	cfg := c.cfg.Config()
	for _, id := range []string{"mock", "other"} {
		p, ok := cfg.Providers.Get(id)
		require.True(t, ok)
		p.Disable = true
		cfg.Providers.Set(id, p)
	}
	require.Empty(t, dispatchModelCatalog(cfg))
}

func TestModelIDListCapsLongCatalogs(t *testing.T) {
	t.Parallel()
	models := make([]catwalk.Model, catalogModelsPerProvider+3)
	for i := range models {
		models[i].ID = fmt.Sprintf("m%d", i)
	}
	list := modelIDList(models)
	require.Contains(t, list, "m0, m1")
	require.NotContains(t, list, fmt.Sprintf("m%d", catalogModelsPerProvider))
	require.True(t, strings.HasSuffix(list, ", and 3 more"), list)
}

// A refused subagent can be moved to another model by agent_send, keeping
// its session, and a restart resumes it there.
func TestAgentSendMovesSubagentToAnotherModel(t *testing.T) {
	t.Parallel()
	c, env := newOverrideTestCoordinator(t)
	ctx := t.Context()
	dispatch, err := c.agentDispatchTool(ctx, config.AgentCoder)
	require.NoError(t, err)
	send := c.agentSendTool()

	parent, err := env.sessions.Create(ctx, "parent")
	require.NoError(t, err)
	assistant, err := env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: "dispatching"}},
	})
	require.NoError(t, err)
	callCtx := context.WithValue(ctx, tools.SessionIDContextKey, parent.ID)
	callCtx = context.WithValue(callCtx, tools.MessageIDContextKey, assistant.ID)

	resp, err := dispatch.Run(callCtx, fantasy.ToolCall{ID: "d1", Name: AgentDispatchToolName, Input: `{"prompt":"do","label":"ir","model":"mock-model"}`})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	var dmeta AgentDispatchResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &dmeta))
	entry, ok := c.dispatched.Get(dispatchKey(parent.ID, dmeta.Label))
	require.True(t, ok)
	sessionID := entry.SessionID

	input := func(extra string) string {
		return `{"label":"` + dmeta.Label + `","message":"carry on"` + extra + `}`
	}
	sendCall := func(extra string) fantasy.ToolResponse {
		resp, err := send.Run(callCtx, fantasy.ToolCall{ID: "s", Name: AgentSendToolName, Input: input(extra)})
		require.NoError(t, err)
		return resp
	}

	// Not switched while it is running.
	require.True(t, entry.running())
	resp = sendCall(`,"model":"other-model","provider":"other"`)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "agent_stop")

	entry.stop("refused")
	require.True(t, entry.awaitSettled(10*time.Second))

	// A model that cannot be served is refused and changes nothing.
	resp = sendCall(`,"model":"gone-model"`)
	require.True(t, resp.IsError)
	require.Equal(t, "mock-model", entry.runner().Model().ModelCfg.Model)

	resp = sendCall(`,"model":"other-model","provider":"other"`)
	require.False(t, resp.IsError, resp.Content)
	var smeta AgentSendResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &smeta))
	require.True(t, smeta.Reopened)
	require.Equal(t, "other-model", smeta.Model)
	require.Equal(t, "other", smeta.Provider)

	entry, ok = c.dispatched.Get(dispatchKey(parent.ID, dmeta.Label))
	require.True(t, ok)
	require.Equal(t, sessionID, entry.SessionID, "the subagent keeps its session")
	require.Equal(t, "other-model", entry.runner().Model().ModelCfg.Model)
	require.Equal(t, "other", entry.runner().Model().ModelCfg.Provider)
	entry.stop("test done")
	require.True(t, entry.awaitSettled(10*time.Second))

	// The transcript records the switch, so a restart resumes on it.
	records := dispatchHistory([]message.Message{
		{ID: assistant.ID, Role: message.Assistant, Parts: []message.ContentPart{
			message.ToolCall{ID: "d1", Name: AgentDispatchToolName, Input: `{"prompt":"do","label":"ir","model":"mock-model"}`, Finished: true},
		}},
		{Role: message.Tool, Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "d1", Name: AgentDispatchToolName, Metadata: mustJSON(t, dmeta)},
			message.ToolResult{ToolCallID: "s", Name: AgentSendToolName, Metadata: mustJSON(t, smeta)},
		}},
	})
	record := records.byLabel[dmeta.Label]
	require.NotNil(t, record)
	require.Equal(t, "other-model", record.Model)
	require.Equal(t, "other", record.Provider)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}
