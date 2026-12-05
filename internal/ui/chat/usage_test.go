package chat

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func TestUsageStepsFallsBackToCounters(t *testing.T) {
	t.Parallel()

	steps := usageSteps([]message.Finish{{
		InputTokens:  10,
		CachedTokens: 5,
		OutputTokens: 2,
	}})
	require.Len(t, steps, 1)
	require.Equal(t, int64(10), steps[0].New)
	require.Equal(t, int64(5), steps[0].Cached)
	require.Equal(t, int64(17), steps[0].Total, "total falls back to the counter sum")
}

func TestUsageStepsSkipsTurnWithoutTokens(t *testing.T) {
	t.Parallel()

	require.Nil(t, usageSteps(nil))
	require.Nil(t, usageSteps([]message.Finish{{Reason: message.FinishReasonCanceled}}))
}

func TestUsageSummary(t *testing.T) {
	t.Parallel()

	steps := []UsageStep{
		{New: 1000, Cached: 2000, Total: 3000},
		{New: 1200, Cached: 800, Total: 5000},
	}
	summary := usageSummary(steps)
	require.Contains(t, summary, "Tokens: 2 steps")
	require.Contains(t, summary, "latest: 1.2K new")
	require.Contains(t, summary, "800 cached")
	require.Contains(t, summary, "8.0K total")

	single := usageSummary([]UsageStep{{New: 100, Cached: 50, Total: 175}})
	require.Contains(t, single, "Tokens: 1 step")
	require.NotContains(t, single, "1 steps")
}

func TestCacheReuseDrop(t *testing.T) {
	t.Parallel()

	require.False(t, cacheReuseDrop(nil))
	require.False(t, cacheReuseDrop([]UsageStep{{Cached: 4096, Total: 5000}}))
	require.False(t,
		cacheReuseDrop([]UsageStep{{Cached: 500, Total: 600}, {Cached: 100, Total: 200}}),
		"small prompts do not warn",
	)
	require.True(t,
		cacheReuseDrop([]UsageStep{{Cached: 4096, Total: 5000}, {Cached: 1000, Total: 2000}}),
	)
	require.False(t,
		cacheReuseDrop([]UsageStep{{Cached: 4096, Total: 5000}, {Cached: 1000, Total: 0}}),
		"a step with no usage cannot bust the cache",
	)
}

func TestTokensPerSecond(t *testing.T) {
	t.Parallel()

	rate, ok := tokensPerSecond(100, 2*time.Second)
	require.True(t, ok)
	require.Equal(t, "50 tok/s", rate)

	rate, ok = tokensPerSecond(4, time.Second)
	require.True(t, ok)
	require.Equal(t, "4.0 tok/s", rate)

	_, ok = tokensPerSecond(0, time.Second)
	require.False(t, ok)
	_, ok = tokensPerSecond(100, 0)
	require.False(t, ok)
}

func TestTurnDuration(t *testing.T) {
	t.Parallel()

	finish := &message.Finish{Time: 10}
	require.Equal(t, 3*time.Second, turnDuration(finish, time.Unix(7, 0)))
	require.Zero(t, turnDuration(nil, time.Unix(7, 0)))
}

func TestUsageReasonLabel(t *testing.T) {
	t.Parallel()

	require.Equal(t, "done", usageReasonLabel(message.FinishReasonEndTurn))
	require.Equal(t, "canceled", usageReasonLabel(message.FinishReasonCanceled))
	require.Equal(t, "truncated", usageReasonLabel(message.FinishReasonMaxTokens))
	require.Equal(t, "tools", usageReasonLabel(message.FinishReasonToolUse))
	require.Equal(t, "error", usageReasonLabel(message.FinishReasonError))
	require.Equal(t, "refused", usageReasonLabel(message.FinishReasonContentFilter))
	require.Equal(t, "unknown", usageReasonLabel(message.FinishReasonUnknown))
	require.Equal(t, "other", usageReasonLabel(message.FinishReason("other")))
}
