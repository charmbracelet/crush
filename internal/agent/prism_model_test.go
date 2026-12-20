package agent

import (
	"context"
	"net/http"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	hyperv2 "charm.land/fantasy/v2/adapters/hyper"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// prismInfo builds the response info a Prism-routed reply carries.
func prismInfo(header http.Header) fantasy.ResponseInfo {
	return fantasy.ResponseInfo{Header: header}
}

func TestPrismRoute(t *testing.T) {
	t.Parallel()

	t.Run("returns the routed model ID, name, and effort", func(t *testing.T) {
		t.Parallel()
		header := http.Header{}
		header.Set(hyperv2.HeaderModelID, "prism-42")
		header.Set(hyperv2.HeaderModelName, "GPT-5.2 Codex Max")
		header.Set(hyperv2.HeaderEffortID, "high")
		header.Set(hyperv2.HeaderEffortName, "High")
		prism, ok := hyperv2.Prism(prismInfo(header))
		require.True(t, ok)
		require.Equal(t, "prism-42", prism.ModelID)
		require.Equal(t, "GPT-5.2 Codex Max", prism.ModelName)
		require.Equal(t, "high", prism.EffortID)
		require.Equal(t, "High", prism.EffortName)
	})

	t.Run("returns no effort when the router did not report one", func(t *testing.T) {
		t.Parallel()
		header := http.Header{}
		header.Set(hyperv2.HeaderModelID, "prism-42")
		header.Set(hyperv2.HeaderModelName, "GPT-5.2 Codex Max")
		prism, ok := hyperv2.Prism(prismInfo(header))
		require.True(t, ok)
		require.Equal(t, "prism-42", prism.ModelID)
		require.Equal(t, "GPT-5.2 Codex Max", prism.ModelName)
		require.Empty(t, prism.EffortID)
		require.Empty(t, prism.EffortName)
	})

	t.Run("returns nothing when not routed through Prism", func(t *testing.T) {
		t.Parallel()
		_, ok := hyperv2.Prism(fantasy.ResponseInfo{})
		require.False(t, ok)

		header := http.Header{}
		header.Set("X-Something-Else", "10")
		route, ok := hyperv2.Prism(prismInfo(header))
		require.False(t, ok)
		require.Empty(t, route.ModelID)
		require.Empty(t, route.ModelName)
		require.Empty(t, route.EffortID)
		require.Empty(t, route.EffortName)
	})

	t.Run("persisted on the assistant message", func(t *testing.T) {
		t.Parallel()
		header := http.Header{}
		header.Set(hyperv2.HeaderModelID, "prism-42")
		header.Set(hyperv2.HeaderModelName, "GPT-5.2 Codex Max")
		header.Set(hyperv2.HeaderEffortID, "high")
		header.Set(hyperv2.HeaderEffortName, "High")

		route, _ := hyperv2.Prism(prismInfo(header))
		msg := message.Message{}
		setPrismModel(&msg, prismModel{
			ID:         route.ModelID,
			Name:       route.ModelName,
			EffortID:   route.EffortID,
			EffortName: route.EffortName,
		})
		require.Equal(t, "prism-42", msg.PrismModelID)
		require.Equal(t, "GPT-5.2 Codex Max", msg.PrismModelName)
		require.Equal(t, "high", msg.PrismModelEffortID)
		require.Equal(t, "High", msg.PrismModelEffortName)
	})
}

const prismCostTestExpectedCost = 0.0002

func prismCostTestInfo(modelID string) fantasy.ResponseInfo {
	header := http.Header{}
	if modelID != "" {
		header.Set(hyperv2.HeaderModelID, modelID)
	}
	return prismInfo(header)
}

func prismCostTestModel(languageModel fantasy.Model) (Model, *config.ConfigStore) {
	selected := catwalk.Model{
		ID:               "prism",
		ContextWindow:    200000,
		DefaultMaxTokens: 10000,
		Pricing: catwalk.Pricing{
			CacheCreate: 20,
			CacheHit:    10,
			Input:       100,
			Output:      1000,
		},
	}
	providers := csync.NewMapFrom(map[string]config.ProviderConfig{
		hyper.Name: {
			ID: hyper.Name,
			Models: []catwalk.Model{
				selected,
				{ID: "prism-42", Pricing: catwalk.Pricing{CacheCreate: 0.2, CacheHit: 0.1, Input: 1, Output: 10}},
				{ID: "prism-84", Pricing: catwalk.Pricing{CacheCreate: 0.4, CacheHit: 0.2, Input: 2, Output: 20}},
			},
		},
	})
	store := config.NewTestStore(&config.Config{Providers: providers})
	model := Model{
		Model:        languageModel,
		CatwalkCfg:   selected,
		ModelCfg:     config.SelectedModel{Provider: hyper.Name, Model: selected.ID},
		ProviderName: hyper.DisplayName,
	}
	return model, store
}

func newPrismCostTestAgent(env fakeEnv, languageModel fantasy.Model) *sessionAgent {
	model, store := prismCostTestModel(languageModel)
	return NewSessionAgent(SessionAgentOptions{
		MCP:          mcp.NewManager(nil),
		Models:       fixedModels(model, model),
		SystemPrompt: "test prompt",
		Sessions:     env.sessions,
		Messages:     env.messages,
		Cfg:          store,
	}).(*sessionAgent)
}

func TestModelForStepCost(t *testing.T) {
	t.Parallel()

	languageModel := &fantasytest.Fake{}
	model, store := prismCostTestModel(languageModel)
	model.FlatRate = true
	agent := &sessionAgent{cfg: store}

	t.Run("uses the routed model pricing without changing selection", func(t *testing.T) {
		t.Parallel()
		actual := agent.modelForStepCost(model, prismCostTestInfo("prism-42"))
		require.Equal(t, "prism-42", actual.CatwalkCfg.ID)
		require.Equal(t, 1.0, actual.CatwalkCfg.Pricing.Input)
		require.Equal(t, model.ModelCfg, actual.ModelCfg)
		require.Same(t, languageModel, actual.Model)
		require.True(t, actual.FlatRate)
		require.Equal(t, hyper.DisplayName, actual.ProviderName)
	})

	t.Run("falls back without routed model metadata", func(t *testing.T) {
		t.Parallel()
		require.Equal(t, model, agent.modelForStepCost(model, prismCostTestInfo("")))
	})

	t.Run("falls back for an unknown routed model", func(t *testing.T) {
		t.Parallel()
		require.Equal(t, model, agent.modelForStepCost(model, prismCostTestInfo("unknown")))
	})

	t.Run("falls back without config", func(t *testing.T) {
		t.Parallel()
		agentWithoutConfig := &sessionAgent{}
		require.Equal(t, model, agentWithoutConfig.modelForStepCost(model, prismCostTestInfo("prism-42")))
	})

	t.Run("ignores Prism metadata for another provider", func(t *testing.T) {
		t.Parallel()
		nonHyper := model
		nonHyper.ModelCfg.Provider = "openai"
		require.Equal(t, nonHyper, agent.modelForStepCost(nonHyper, prismCostTestInfo("prism-42")))
	})
}

func TestHyperStepsCostUsesEachRoutedModel(t *testing.T) {
	t.Parallel()

	model, store := prismCostTestModel(nil)
	agent := &sessionAgent{cfg: store}
	steps := []StepResult{
		{Response: fantasy.Response{
			Usage: fantasy.Usage{InputTokens: 1_000_000, OutputTokens: 2_000_000},
			Info:  prismCostTestInfo("prism-42"),
		}},
		{Response: fantasy.Response{
			Usage: fantasy.Usage{InputTokens: 3_000_000},
			Info:  prismCostTestInfo("prism-84"),
		}},
		{Response: fantasy.Response{
			Usage: fantasy.Usage{OutputTokens: 1_000_000},
		}},
	}

	cost := agent.hyperStepsCost(model, steps)
	require.NotNil(t, cost)
	require.Equal(t, 1027.0, *cost)
}

func TestUsageCostIncludesEveryTokenBucket(t *testing.T) {
	t.Parallel()

	pricing := catwalk.Pricing{CacheCreate: 10, CacheHit: 20, Input: 30, Output: 40}
	// v2 reports cached tokens inside InputTokens, so the fresh remainder
	// is what the input price applies to.
	usage := fantasy.Usage{
		CacheWriteTokens: 1_000_000,
		CacheReadTokens:  2_000_000,
		InputTokens:      6_000_000,
		OutputTokens:     4_000_000,
	}
	require.Equal(t, 300.0, usageCost(pricing, usage))
}

func TestSummarizeCapturesPrismModel(t *testing.T) {
	t.Parallel()

	header := http.Header{}
	header.Set(hyperv2.HeaderModelID, "prism-42")
	header.Set(hyperv2.HeaderModelName, "GPT-5.2 Codex Max")
	header.Set(hyperv2.HeaderEffortID, "high")
	header.Set(hyperv2.HeaderEffortName, "High")
	header.Set(hyperv2.HeaderCreditSavings, "1.5")

	model := prismFake(prismInfo(header))

	env := testEnv(t)
	agent := newPrismCostTestAgent(env, model)

	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "hello"}},
	})
	require.NoError(t, err)

	require.NoError(t, agent.Summarize(ctx, sess.ID, agent.Model(), "", ProviderOptions{}, nil))

	updated, err := env.sessions.Get(ctx, sess.ID)
	require.NoError(t, err)
	require.NotEmpty(t, updated.SummaryMessageID)
	require.InDelta(t, prismCostTestExpectedCost, updated.Cost, 1e-12)

	summary, err := env.messages.Get(ctx, updated.SummaryMessageID)
	require.NoError(t, err)
	require.True(t, summary.IsSummaryMessage)
	require.Equal(t, "prism-42", summary.PrismModelID)
	require.Equal(t, "GPT-5.2 Codex Max", summary.PrismModelName)
	require.Equal(t, "high", summary.PrismModelEffortID)
	require.Equal(t, "High", summary.PrismModelEffortName)
	require.NotNil(t, summary.PrismHypercreditSavings)
	require.Equal(t, 1.5, *summary.PrismHypercreditSavings)
	require.Nil(t, summary.PrismDollarSavings)
}

func TestRunUsesPrismRoutedModelCost(t *testing.T) {
	t.Parallel()

	header := http.Header{}
	header.Set(hyperv2.HeaderModelID, "prism-42")
	header.Set(hyperv2.HeaderModelName, "GPT-5.2 Codex Max")

	model := prismFake(prismInfo(header))
	env := testEnv(t)
	agent := newPrismCostTestAgent(env, model)
	sess, err := env.sessions.Create(t.Context(), "test")
	require.NoError(t, err)
	_, err = env.messages.Create(t.Context(), sess.ID, message.CreateMessageParams{
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "existing prompt"}},
	})
	require.NoError(t, err)

	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hello"})
	require.NoError(t, err)
	updated, err := env.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.InDelta(t, prismCostTestExpectedCost, updated.Cost, 1e-12)
}

func TestGenerateTitleUsesPrismRoutedModelCost(t *testing.T) {
	t.Parallel()

	header := http.Header{}
	header.Set(hyperv2.HeaderModelID, "prism-42")
	header.Set(hyperv2.HeaderModelName, "GPT-5.2 Codex Max")

	model := prismFake(prismInfo(header))
	env := testEnv(t)
	agent := newPrismCostTestAgent(env, model)
	sess, err := env.sessions.Create(t.Context(), "New Session")
	require.NoError(t, err)

	agent.GenerateTitle(t.Context(), sess.ID, "hello")
	updated, err := env.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Equal(t, "A summary.", updated.Title)
	require.InDelta(t, prismCostTestExpectedCost, updated.Cost, 1e-12)
}

// prismFake streams a short text reply whose response info carries the Prism
// routing headers, with a fixed usage report.
func prismFake(info fantasy.ResponseInfo) *fantasytest.Fake {
	return &fantasytest.Fake{Reply: func(context.Context, int, *fantasy.Request) fantasytest.Turn {
		return fantasytest.Turn{
			Parts:      []fantasy.Part{fantasy.TextPart("A summary.")},
			Info:       &info,
			Usage:      fantasy.Usage{InputTokens: 100, OutputTokens: 10},
			FinishInfo: &info,
		}
	}}
}

func TestPrismSavings(t *testing.T) {
	t.Parallel()

	t.Run("returns both savings figures when reported", func(t *testing.T) {
		t.Parallel()
		header := http.Header{}
		header.Set(hyperv2.HeaderCreditSavings, "1.5")
		header.Set(hyperv2.HeaderDollarSavings, "0.002")
		route, ok := hyperv2.Prism(prismInfo(header))
		require.True(t, ok)
		require.NotNil(t, route.CreditSavings)
		require.Equal(t, 1.5, *route.CreditSavings)
		require.NotNil(t, route.DollarSavings)
		require.Equal(t, 0.002, *route.DollarSavings)
	})

	t.Run("reads savings from trailers, as a stream reports them", func(t *testing.T) {
		t.Parallel()
		info := fantasy.ResponseInfo{
			Header:  http.Header{},
			Trailer: http.Header{hyperv2.HeaderCreditSavings: []string{"2.5"}},
		}
		route, ok := hyperv2.Prism(info)
		require.True(t, ok)
		require.NotNil(t, route.CreditSavings)
		require.Equal(t, 2.5, *route.CreditSavings)
	})

	t.Run("returns nothing when not reported", func(t *testing.T) {
		t.Parallel()
		route, ok := hyperv2.Prism(fantasy.ResponseInfo{})
		require.False(t, ok)
		require.Nil(t, route.CreditSavings)
		require.Nil(t, route.DollarSavings)
	})

	t.Run("returns nil when malformed", func(t *testing.T) {
		t.Parallel()
		header := http.Header{}
		header.Set(hyperv2.HeaderModelID, "prism-42")
		header.Set(hyperv2.HeaderCreditSavings, "not-a-number")
		route, ok := hyperv2.Prism(prismInfo(header))
		require.True(t, ok, "the route is still known")
		require.Nil(t, route.CreditSavings)
		require.Nil(t, route.DollarSavings)
	})
}
