package agent

import (
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

func TestUsageIsZero(t *testing.T) {
	t.Parallel()

	require.True(t, usageIsZero(fantasy.Usage{}))
	require.False(t, usageIsZero(fantasy.Usage{InputTokens: 1}))
	require.False(t, usageIsZero(fantasy.Usage{OutputTokens: 1}))
	require.False(t, usageIsZero(fantasy.Usage{ReasoningTokens: 1}))
	require.False(t, usageIsZero(fantasy.Usage{CacheWriteTokens: 1}))
	require.False(t, usageIsZero(fantasy.Usage{CacheReadTokens: 1}))
}

func TestFallbackStepUsageKeepsProviderUsage(t *testing.T) {
	t.Parallel()

	usage := fantasy.Usage{
		InputTokens:  10,
		OutputTokens: 5,
	}
	step := StepResult{
		Response: fantasy.Response{Usage: usage},
	}

	fallbackUsage, estimated := fallbackStepUsage(nil, step)
	require.False(t, estimated)
	require.Equal(t, usage, fallbackUsage)
}

func TestFallbackStepUsageEstimatesPromptAndAssistantText(t *testing.T) {
	t.Parallel()

	messages := []fantasy.Message{
		fantasy.User("please explain the implementation details"),
	}
	step := StepResult{
		Response: fantasy.Response{
			Message: fantasy.Assistant("the implementation stores state safely"),
		},
	}

	usage, estimated := fallbackStepUsage(messages, step)
	require.True(t, estimated)
	require.Positive(t, usage.InputTokens)
	require.Positive(t, usage.OutputTokens)
}

func TestFallbackStepUsageEstimatesReasoning(t *testing.T) {
	t.Parallel()

	messages := []fantasy.Message{
		{
			Role:  fantasy.RoleAssistant,
			Parts: []fantasy.Part{{Kind: fantasy.PartReasoning, Reasoning: &fantasy.Reasoning{Text: "first reason about the request"}}},
		},
	}
	step := StepResult{
		Response: fantasy.Response{
			Message: fantasy.Message{Role: fantasy.RoleAssistant, Parts: []fantasy.Part{
				{Kind: fantasy.PartReasoning, Reasoning: &fantasy.Reasoning{Text: "second reason about the answer"}},
			}},
		},
	}

	usage, estimated := fallbackStepUsage(messages, step)
	require.True(t, estimated)
	require.Positive(t, usage.InputTokens)
	require.Positive(t, usage.OutputTokens)
}

func TestFallbackStepUsageEstimatesToolCalls(t *testing.T) {
	t.Parallel()

	call := fantasy.ToolCall{ID: "tool-call-1", Name: "view", Input: []byte(`{"file_path":"/tmp/example.go"}`)}
	step := StepResult{
		Response: fantasy.Response{
			Message: fantasy.Message{Role: fantasy.RoleAssistant, Parts: []fantasy.Part{
				fantasy.ToolCallPart(call),
			}},
		},
		ToolCalls: []fantasy.ToolCall{call},
	}

	usage, estimated := fallbackStepUsage(nil, step)
	require.True(t, estimated)
	require.Zero(t, usage.InputTokens)
	require.Positive(t, usage.OutputTokens)
}

func TestFallbackStepUsageEstimatesToolResults(t *testing.T) {
	t.Parallel()

	messages := []fantasy.Message{
		{
			Role: fantasy.RoleTool,
			Parts: []fantasy.Part{
				fantasy.ToolResultPart(fantasy.ToolResult{
					CallID: "tool-call-1",
					Parts:  []fantasy.Part{fantasy.TextPart("file contents returned by the tool")},
				}),
				fantasy.ToolResultPart(fantasy.ToolResult{
					CallID:  "tool-call-2",
					Parts:   []fantasy.Part{fantasy.TextPart("permission denied")},
					IsError: true,
				}),
				fantasy.ToolResultPart(fantasy.ToolResult{
					CallID: "tool-call-3",
					Parts: []fantasy.Part{
						fantasy.TextPart("screenshot"),
						fantasy.FilePart("image/png", []byte("abc123")),
					},
				}),
			},
		},
	}

	usage, estimated := fallbackStepUsage(messages, StepResult{})
	require.True(t, estimated)
	require.Positive(t, usage.InputTokens)
	require.Zero(t, usage.OutputTokens)
}

// Provider-executed tool results arrive as provider parts on the assistant
// message and count as model output.
func TestFallbackStepUsageCountsProviderPartsAsOutput(t *testing.T) {
	t.Parallel()

	step := StepResult{
		Response: fantasy.Response{
			Message: fantasy.Message{Role: fantasy.RoleAssistant, Parts: []fantasy.Part{
				{
					Kind: fantasy.PartProvider,
					Provider: &fantasy.ProviderBlock{
						Producer: "fake",
						Type:     "web_search_call",
						Data:     []byte(`{"type":"web_search_call","result":"provider-executed result"}`),
					},
				},
			}},
		},
	}

	usage, estimated := fallbackStepUsage(nil, step)
	require.True(t, estimated)
	require.Positive(t, usage.OutputTokens)
}

func TestFallbackStepUsageReturnsZeroWithoutContent(t *testing.T) {
	t.Parallel()

	usage, estimated := fallbackStepUsage(nil, StepResult{})
	require.False(t, estimated)
	require.True(t, usageIsZero(usage))
}

func TestUpdateSessionUsageSkipsEstimatedCost(t *testing.T) {
	t.Parallel()

	agent := &sessionAgent{}
	currentSession := &session.Session{ID: "session-id", Cost: 1.25}
	model := Model{CatwalkCfg: catwalk.Model{Pricing: catwalk.Pricing{Input: 10, Output: 20}}}
	usage := fantasy.Usage{InputTokens: 1000, OutputTokens: 2000}

	agent.updateSessionUsage(model, currentSession, usage, nil, true)

	require.Equal(t, 1.25, currentSession.Cost)
	require.Equal(t, int64(1000), currentSession.PromptTokens)
	require.Equal(t, int64(2000), currentSession.CompletionTokens)
	require.True(t, currentSession.EstimatedUsage)
}

func TestUpdateSessionUsageCountsCacheTokensAsContext(t *testing.T) {
	t.Parallel()

	agent := &sessionAgent{}
	model := Model{CatwalkCfg: catwalk.Model{Pricing: catwalk.Pricing{Input: 10, Output: 20}}}

	// v2's InputTokens includes the cached tokens: the cache buckets are
	// already part of it, so the reported input count is the context.
	currentSession := &session.Session{ID: "session-id"}
	agent.updateSessionUsage(model, currentSession, fantasy.Usage{
		InputTokens:      45_100,
		CacheReadTokens:  40_000,
		CacheWriteTokens: 5_000,
		OutputTokens:     10,
	}, nil, false)
	require.Equal(t, int64(45_100), currentSession.PromptTokens)

	// Cache expired (e.g. after idling past the TTL): nothing is read and
	// the whole prompt is re-created. The context is just as large.
	currentSession = &session.Session{ID: "session-id"}
	agent.updateSessionUsage(model, currentSession, fantasy.Usage{
		InputTokens:      45_200,
		CacheWriteTokens: 45_000,
		OutputTokens:     10,
	}, nil, false)
	require.Equal(t, int64(45_200), currentSession.PromptTokens)
}

func TestUpdateSessionUsageKeepsCountersForZeroUsage(t *testing.T) {
	t.Parallel()

	agent := &sessionAgent{}
	currentSession := &session.Session{
		ID:               "session-id",
		PromptTokens:     123,
		CompletionTokens: 456,
		Cost:             1.25,
	}
	model := Model{CatwalkCfg: catwalk.Model{Pricing: catwalk.Pricing{Input: 10, Output: 20}}}

	agent.updateSessionUsage(model, currentSession, fantasy.Usage{}, nil, false)

	require.Equal(t, 1.25, currentSession.Cost)
	require.Equal(t, int64(123), currentSession.PromptTokens)
	require.Equal(t, int64(456), currentSession.CompletionTokens)
}

func TestUpdateSessionUsagePreservesOmittedCountersForPartialUsage(t *testing.T) {
	t.Parallel()

	agent := &sessionAgent{}
	currentSession := &session.Session{
		ID:               "session-id",
		PromptTokens:     123,
		CompletionTokens: 456,
	}
	model := Model{CatwalkCfg: catwalk.Model{Pricing: catwalk.Pricing{Input: 10, Output: 20}}}
	usage := fantasy.Usage{InputTokens: 789}

	agent.updateSessionUsage(model, currentSession, usage, nil, false)

	require.Equal(t, int64(789), currentSession.PromptTokens)
	require.Equal(t, int64(456), currentSession.CompletionTokens)
}

func TestUpdateSessionUsagePreservesCountersForCacheOnlyUsage(t *testing.T) {
	t.Parallel()

	agent := &sessionAgent{}
	currentSession := &session.Session{
		ID:               "session-id",
		PromptTokens:     123,
		CompletionTokens: 456,
	}
	model := Model{CatwalkCfg: catwalk.Model{Pricing: catwalk.Pricing{Input: 10, Output: 20}}}
	usage := fantasy.Usage{CacheReadTokens: 100}

	agent.updateSessionUsage(model, currentSession, usage, nil, false)

	require.Equal(t, int64(123), currentSession.PromptTokens)
	require.Equal(t, int64(456), currentSession.CompletionTokens)
}

func TestUpdateSessionUsagePreservesPromptForOutputOnlyUsage(t *testing.T) {
	t.Parallel()

	agent := &sessionAgent{}
	currentSession := &session.Session{
		ID:               "session-id",
		PromptTokens:     123,
		CompletionTokens: 456,
	}
	model := Model{CatwalkCfg: catwalk.Model{Pricing: catwalk.Pricing{Input: 10, Output: 20}}}
	usage := fantasy.Usage{OutputTokens: 50}

	agent.updateSessionUsage(model, currentSession, usage, nil, false)

	require.Equal(t, int64(123), currentSession.PromptTokens)
	require.Equal(t, int64(50), currentSession.CompletionTokens)
}

func TestUpdateSessionUsageKeepsCountersForEstimatedZeroUsage(t *testing.T) {
	t.Parallel()

	currentSession := &session.Session{
		ID:               "session-id",
		PromptTokens:     123,
		CompletionTokens: 456,
		Cost:             1.25,
	}
	agent := &sessionAgent{}
	model := Model{CatwalkCfg: catwalk.Model{Pricing: catwalk.Pricing{Input: 10, Output: 20}}}

	agent.updateSessionUsage(model, currentSession, fantasy.Usage{}, nil, true)

	require.Equal(t, 1.25, currentSession.Cost)
	require.Equal(t, int64(123), currentSession.PromptTokens)
	require.Equal(t, int64(456), currentSession.CompletionTokens)
}

func TestUpdateSessionUsageAddsProviderCost(t *testing.T) {
	t.Parallel()

	agent := &sessionAgent{}
	currentSession := &session.Session{ID: "session-id", Cost: 1.25}
	model := Model{CatwalkCfg: catwalk.Model{Pricing: catwalk.Pricing{Input: 10, Output: 20}}}
	usage := fantasy.Usage{InputTokens: 1000, OutputTokens: 2000}

	agent.updateSessionUsage(model, currentSession, usage, nil, false)

	require.Equal(t, 1.3, currentSession.Cost)
	require.Equal(t, int64(1000), currentSession.PromptTokens)
	require.Equal(t, int64(2000), currentSession.CompletionTokens)
	require.False(t, currentSession.EstimatedUsage)
}
