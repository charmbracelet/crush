package compaction

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func userMsg(text string) message.Message {
	return message.Message{
		ID:    "u-" + text,
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: text}},
	}
}

func assistantMsg(text string) message.Message {
	return message.Message{
		ID:    "a-" + text,
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: text}},
	}
}

// filler builds a message of roughly n tokens under Estimate.
func filler(role message.MessageRole, id string, n int) message.Message {
	return message.Message{
		ID:    id,
		Role:  role,
		Parts: []message.ContentPart{message.TextContent{Text: strings.Repeat("x", n*charsPerToken)}},
	}
}

// turn builds a user turn: the user message plus an assistant reply, both
// sized so that each message is about n tokens.
func turn(id string, n int) []message.Message {
	return []message.Message{
		filler(message.User, "u-"+id, n),
		filler(message.Assistant, "a-"+id, n),
	}
}

func TestReserve(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		contextWindow   int64
		maxOutputTokens int64
		threshold       int
		want            int64
	}{
		{name: "unknown window reserves nothing", contextWindow: 0, want: 0},
		// These three pin the historical thresholds: adding output-aware
		// reservation must not move compaction for models that report no
		// max output.
		{name: "200k window keeps 20 percent", contextWindow: 200_000, want: 40_000},
		{name: "128k window keeps 20 percent", contextWindow: 128_000, want: 25_600},
		{name: "large window keeps a fixed buffer", contextWindow: 400_000, want: 20_000},
		{name: "small pending completion leaves the base reserve", contextWindow: 200_000, maxOutputTokens: 8_000, want: 40_000},
		{name: "pending completion above the base raises the reserve", contextWindow: 200_000, maxOutputTokens: 45_000, want: 45_000},
		{name: "pending completion is capped at a quarter of the window", contextWindow: 200_000, maxOutputTokens: 120_000, want: 50_000},
		{name: "fixed buffer wins until the completion exceeds it", contextWindow: 1_000_000, maxOutputTokens: 10_000, want: 20_000},
		{name: "completion above the fixed buffer is honored", contextWindow: 1_000_000, maxOutputTokens: 100_000, want: 100_000},
		{name: "threshold replaces the fixed buffer", contextWindow: 1_000_000, threshold: 50, want: 500_000},
		{name: "threshold replaces the small window ratio", contextWindow: 200_000, threshold: 90, want: 20_000},
		{name: "threshold near the edge", contextWindow: 128_000, threshold: 99, want: 1_280},
		{name: "pending completion still fits under a late threshold", contextWindow: 200_000, maxOutputTokens: 30_000, threshold: 95, want: 30_000},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, Reserve(tt.contextWindow, tt.maxOutputTokens, tt.threshold))
		})
	}
}

func TestShouldCompact(t *testing.T) {
	t.Parallel()

	require.False(t, ShouldCompact(999_999, 0, 0, 0), "an unknown window must never trigger compaction")
	require.False(t, ShouldCompact(999_999, 0, 0, 50), "a threshold must not trigger compaction on an unknown window")
	require.False(t, ShouldCompact(100_000, 200_000, 0, 0))
	require.True(t, ShouldCompact(160_000, 200_000, 0, 0), "reserve is 40k, so 160k used is at the line")
	require.False(t, ShouldCompact(159_999, 200_000, 0, 0))
	// The 64k completion is capped to a 50k reserve, so the session has to
	// compact once 50k or less is left rather than at the usual 40k.
	require.False(t, ShouldCompact(149_999, 200_000, 64_000, 0))
	require.True(t, ShouldCompact(150_000, 200_000, 64_000, 0), "a pending completion must fit before the next request")
	require.True(t, ShouldCompact(100_000, 200_000, 0, 50), "a 50% threshold compacts at half the window")
	require.False(t, ShouldCompact(99_999, 200_000, 0, 50))
}

func TestPlanKeepsNothingWhenTheTranscriptFits(t *testing.T) {
	t.Parallel()

	msgs := append(turn("1", 100), turn("2", 100)...)
	require.False(t, Plan(msgs, Policy{KeepRecentTokens: 20_000, MinTailTurns: 2}).Found)
}

func TestPlanCutsAtATurnBoundary(t *testing.T) {
	t.Parallel()

	// Six turns of 4k tokens each against a 10k tail budget: the newest
	// three turns are ~12k, so the cut lands on the turn that reaches the
	// budget and the summarized region stays a whole number of turns.
	var msgs []message.Message
	for i := range 6 {
		msgs = append(msgs, turn(string(rune('a'+i)), 2_000)...)
	}

	plan := Plan(msgs, Policy{KeepRecentTokens: 10_000, MinTailTurns: 2})
	require.True(t, plan.Found)
	// The budget is reached partway through turn 4 (index 6), and the cut
	// snaps forward to the next boundary: the tail may come in under budget,
	// but it always starts a clean turn.
	require.Equal(t, 8, plan.Index)
	require.Zero(t, plan.Index%2, "the cut must fall on a turn boundary")
	require.Equal(t, 8, plan.Summarized)
	require.Equal(t, 4, plan.Kept)
	require.Equal(t, len(msgs)-plan.Index, plan.Kept)
	require.Equal(t, msgs[plan.Index].ID, plan.MessageID)
	require.Equal(t, int64(8_000), plan.KeptTokens)
	require.Equal(t, 2, countTurns(msgs[plan.Index:]))
}

func TestPlanNeverSplitsAToolCallFromItsResult(t *testing.T) {
	t.Parallel()

	msgs := []message.Message{
		userMsg("start"),
		filler(message.Assistant, "a-big", 4_000),
		{
			ID:   "tool",
			Role: message.Tool,
			Parts: []message.ContentPart{
				message.ToolResult{ToolCallID: "call-1", Name: "view", Content: strings.Repeat("y", 4_000*charsPerToken)},
			},
		},
	}
	for i := range 3 {
		msgs = append(msgs, turn(string(rune('a'+i)), 2_000)...)
	}

	plan := Plan(msgs, Policy{KeepRecentTokens: 5_000, MinTailTurns: 1})
	require.True(t, plan.Found)
	require.NotEqual(t, message.Tool, msgs[plan.Index].Role, "a retained region cannot begin with an orphaned tool result")
	require.NotEqual(t, message.Tool, msgs[plan.Index-1].Role)
}

func TestPlanEnforcesMinimumTailTurns(t *testing.T) {
	t.Parallel()

	msgs := append(turn("1", 5_000), turn("2", 10)...)
	msgs = append(msgs, turn("3", 10)...)

	// The budget is satisfied inside turn 3, but the policy insists on two
	// turns and there is room for them, so the cut walks back to the start of
	// turn 2.
	plan := Plan(msgs, Policy{KeepRecentTokens: 5, MinTailTurns: 2, MaxTailTokens: 5_000})
	require.True(t, plan.Found)
	require.Equal(t, 2, plan.Index)
	require.Equal(t, "u-2", plan.MessageID)
	require.Equal(t, 2, countTurns(msgs[plan.Index:]))
}

// TestPlanTurnFloorCannotBreakTheBudget is the regression that left a session
// at 98% after compacting: one agentic turn is now routinely worth more than
// the entire tail budget, so insisting on two of them retains the working set
// the compaction was meant to free.
func TestPlanTurnFloorCannotBreakTheBudget(t *testing.T) {
	t.Parallel()

	msgs := append(turn("1", 5_000), turn("2", 40_000)...)
	msgs = append(msgs, turn("3", 30_000)...)

	plan := Plan(msgs, Policy{KeepRecentTokens: 5_000, MinTailTurns: 2})
	require.True(t, plan.Found)
	require.Equal(t, 1, countTurns(msgs[plan.Index:]),
		"a second turn is dropped rather than doubling an already oversized tail")
	require.Equal(t, "u-3", plan.MessageID)
	require.Less(t, plan.KeptTokens, EstimateAll(msgs),
		"turns stay whole, but the compaction still has to free something")
}

// TestPlanReplacesAtLeastHalf covers compaction firing early, as a low
// auto-summarize threshold makes it: the window-sized tail then covers almost
// the whole transcript, and without a cap a checkpoint replaced two messages
// and kept the other 138 verbatim.
func TestPlanReplacesAtLeastHalf(t *testing.T) {
	t.Parallel()

	var msgs []message.Message
	for i := range 70 {
		msgs = append(msgs, turn(strings.Repeat("t", i+1), 1_000)...)
	}
	// 140k of transcript against a 137k tail budget.
	plan := Plan(msgs, Policy{KeepRecentTokens: 137_000, MinTailTurns: 2})
	require.True(t, plan.Found)
	require.LessOrEqual(t, plan.KeptTokens, int64(70_000))
	require.GreaterOrEqual(t, plan.Summarized, plan.Kept)
	require.Zero(t, plan.Index%2, "a whole-turn cut fits, so it is preferred")
}

func TestPlanNeedsAUserBoundary(t *testing.T) {
	t.Parallel()

	msgs := []message.Message{
		userMsg("only turn"),
		filler(message.Assistant, "a-1", 30_000),
	}
	require.False(t, Plan(msgs, Policy{KeepRecentTokens: 1_000, MinTailTurns: 1}).Found,
		"the single user message cannot be summarized away")
}

func TestPlanIgnoresNonPositiveBudgets(t *testing.T) {
	t.Parallel()

	msgs := append(turn("1", 100), turn("2", 100)...)
	require.False(t, Plan(msgs, Policy{KeepRecentTokens: 0}).Found)
	require.False(t, Plan(nil, Policy{KeepRecentTokens: 1_000}).Found)
}

func TestCheckpointOutputBudget(t *testing.T) {
	t.Parallel()

	// A model whose default is smaller than the cap keeps its default.
	tokens, tight := CheckpointOutputBudget(200_000, 10_000, 4_096)
	require.Equal(t, int64(4_096), tokens)
	require.False(t, tight)

	// A generous default is capped: a checkpoint longer than this is a
	// transcript rather than a distillation.
	tokens, tight = CheckpointOutputBudget(200_000, 10_000, 64_000)
	require.Equal(t, int64(MaxCheckpointTokens), tokens)
	require.False(t, tight)

	// An unset model default falls back to the cap.
	tokens, _ = CheckpointOutputBudget(200_000, 10_000, 0)
	require.Equal(t, int64(MaxCheckpointTokens), tokens)

	// A nearly-full window only gets what is actually left.
	tokens, tight = CheckpointOutputBudget(200_000, 196_000, 0)
	require.Equal(t, int64(4_000), tokens)
	require.False(t, tight)

	// Below the floor the request is still sent, flagged so the caller can
	// warn that the checkpoint will be thin.
	tokens, tight = CheckpointOutputBudget(200_000, 199_900, 0)
	require.Equal(t, int64(MinCheckpointTokens), tokens)
	require.True(t, tight)

	// An unknown window cannot constrain anything.
	tokens, tight = CheckpointOutputBudget(0, 0, 0)
	require.Equal(t, int64(MaxCheckpointTokens), tokens)
	require.False(t, tight)
}

func TestReasoningOutputBudget(t *testing.T) {
	t.Parallel()

	// Reasoning gets the model's own allowance on top of the checkpoint.
	require.Equal(t, int64(128_000), ReasoningOutputBudget(1_000_000, 100_000, 128_000, MaxCheckpointTokens))

	// It never asks for more than the window has left.
	require.Equal(t, int64(50_000), ReasoningOutputBudget(200_000, 150_000, 128_000, MaxCheckpointTokens))

	// Nor for less than the checkpoint already had.
	require.Equal(t, int64(MinCheckpointTokens), ReasoningOutputBudget(200_000, 199_900, 128_000, MinCheckpointTokens))
	require.Equal(t, int64(MaxCheckpointTokens), ReasoningOutputBudget(200_000, 10_000, 0, MaxCheckpointTokens))

	// An unknown window cannot constrain anything.
	require.Equal(t, int64(64_000), ReasoningOutputBudget(0, 10_000, 64_000, MaxCheckpointTokens))
}

func TestEstimate(t *testing.T) {
	t.Parallel()

	require.Zero(t, Estimate(message.Message{}))
	require.Equal(t, int64(3), Estimate(userMsg("abcdefghyyyy")))

	toolCall := message.Message{
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.ToolCall{Name: "view", Input: "abcd"}},
	}
	require.Equal(t, int64(framingTokens+2), Estimate(toolCall))

	toolResult := message.Message{
		Role:  message.Tool,
		Parts: []message.ContentPart{message.ToolResult{Name: "view", Content: "abcd"}},
	}
	require.Equal(t, int64(framingTokens+1), Estimate(toolResult))

	image := message.Message{
		Role:  message.User,
		Parts: []message.ContentPart{message.BinaryContent{MIMEType: "image/png", Data: make([]byte, 100_000)}},
	}
	require.Equal(t, int64(imageTokens), Estimate(image))

	text := message.Message{
		Role:  message.User,
		Parts: []message.ContentPart{message.BinaryContent{MIMEType: "text/plain", Data: []byte("abcdefgh")}},
	}
	require.Equal(t, int64(2), Estimate(text))
}

func TestEstimateAll(t *testing.T) {
	t.Parallel()

	require.Equal(t, Estimate(userMsg("hello"))+Estimate(assistantMsg("world")),
		EstimateAll([]message.Message{userMsg("hello"), assistantMsg("world")}))
}

// TestEstimateIgnoresToolMetadata is the difference between a session that
// compacts when it is nearly full and one that compacts at a quarter of its
// window: tool metadata is bookkeeping for the TUI and never reaches a
// provider, so counting it invented hundreds of thousands of tokens.
func TestEstimateIgnoresToolMetadata(t *testing.T) {
	t.Parallel()

	withMeta := message.Message{
		Role: message.Tool,
		Parts: []message.ContentPart{message.ToolResult{
			Name: "bash", Content: "abcd", Metadata: strings.Repeat("m", 100_000),
		}},
	}
	without := message.Message{
		Role:  message.Tool,
		Parts: []message.ContentPart{message.ToolResult{Name: "bash", Content: "abcd"}},
	}
	require.Equal(t, Estimate(without), Estimate(withMeta))
}

// TestEstimateBillsToolResultImagesByTile keeps a screenshot from being priced
// at the length of its base64 encoding, which is three quarters bigger than
// the bytes and unrelated to what a provider charges.
func TestEstimateBillsToolResultImagesByTile(t *testing.T) {
	t.Parallel()

	screenshot := message.Message{
		Role: message.Tool,
		Parts: []message.ContentPart{message.ToolResult{
			Name: "view", MIMEType: "image/png", Data: strings.Repeat("Q", 400_000),
		}},
	}
	require.Equal(t, int64(framingTokens+imageTokens), Estimate(screenshot))

	raw := message.Message{
		Role:  message.Tool,
		Parts: []message.ContentPart{message.ToolResult{Name: "read_mcp_resource", Data: strings.Repeat("Q", 4_000)}},
	}
	require.Equal(t, int64(framingTokens+1_000), Estimate(raw))
}

func TestTailBudget(t *testing.T) {
	t.Parallel()

	// An explicit configuration is what the user asked for.
	require.Equal(t, int64(8_000), TailBudget(600_000, 8_000))
	// Up to a share of the window, so a tail sized for a large model does not
	// fill a smaller one after a model switch.
	require.Equal(t, int64(20_000), TailBudget(80_000, 40_000))
	require.Equal(t, int64(MinTailTokens), TailBudget(8_192, 40_000))
	require.Equal(t, int64(40_000), TailBudget(0, 40_000))
	// Otherwise the window decides, because a fifth of a frontier model is not
	// a fifth of a phone model.
	require.Equal(t, int64(90_000), TailBudget(600_000, 0))
	require.Equal(t, int64(9_830), TailBudget(65_536, 0))
	// Small windows still keep something usable, and an unknown window falls
	// back to the documented default.
	require.Equal(t, int64(MinTailTokens), TailBudget(8_192, 0))
	require.Equal(t, DefaultPolicy.KeepRecentTokens, TailBudget(0, 0))
}
