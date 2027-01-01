package agent

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

// recordingModel is a [fantasy.LanguageModel] that keeps a rendering of every
// call it receives, so tests can assert on what actually reached the model.
type recordingModel struct {
	calls     []string
	sent      []fantasy.Call
	maxOutput []int64
	text      string
	fail      error
}

func (m *recordingModel) Generate(context.Context, fantasy.Call) (*fantasy.Response, error) {
	return &fantasy.Response{}, nil
}

func (m *recordingModel) Stream(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	if m.fail != nil {
		return nil, m.fail
	}
	m.calls = append(m.calls, fmt.Sprintf("%+v", call))
	m.sent = append(m.sent, call)
	m.maxOutput = append(m.maxOutput, derefMaxTokens(call.MaxOutputTokens))
	text := m.text
	return func(yield func(fantasy.StreamPart) bool) {
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "1"})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: text})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "1"})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
	}, nil
}

func (m *recordingModel) GenerateObject(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return nil, nil
}

func (m *recordingModel) StreamObject(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, nil
}

func (m *recordingModel) Provider() string { return "fake" }
func (m *recordingModel) Model() string    { return "fake-model" }

// derefMaxTokens reports 0 when the caller left max_tokens to the provider.
func derefMaxTokens(tokens *int64) int64 {
	if tokens == nil {
		return 0
	}
	return *tokens
}

// seedSizedTurns creates turns user/assistant pairs whose text is about the
// given number of context tokens each.
func seedSizedTurns(t *testing.T, env fakeEnv, sessionID string, turns, tokensPerMessage int) {
	t.Helper()

	body := strings.Repeat("x", tokensPerMessage*4)
	for i := range turns {
		for _, role := range []message.MessageRole{message.User, message.Assistant} {
			_, err := env.messages.Create(t.Context(), sessionID, message.CreateMessageParams{
				Role:  role,
				Parts: []message.ContentPart{message.TextContent{Text: fmt.Sprintf("%s turn %d %s", role, i, body)}},
			})
			require.NoError(t, err)
		}
	}
}

func TestSummarizeKeepsRecentTurnsVerbatim(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the new checkpoint"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	// Eight turns well past the retained-tail budget.
	seedSizedTurns(t, env, sess.ID, 8, 5_000)

	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", fantasy.ProviderOptions{}, nil))

	updated, err := env.sessions.Get(ctx, sess.ID)
	require.NoError(t, err)
	require.NotEmpty(t, updated.SummaryMessageID)
	require.NotEmpty(t, updated.SummaryCutMessageID, "the checkpoint must record where the retained tail starts")
	require.Positive(t, updated.PromptTokens, "a compacted session does not start from an empty context")

	require.Len(t, model.calls, 1)
	require.Equal(t, int64(10_000), model.maxOutput[0], "the request keeps to the model's own limit")
	require.NotContains(t, model.calls[0], "turn 7", "the retained tail must not be re-sent to be summarized")
	require.Contains(t, model.calls[0], "turn 0", "the replaced region is what the checkpoint is built from")
	require.NotContains(t, model.calls[0], "todo list is currently empty",
		"the summarizer has no tools, so the todo reminder must not reach it")

	view, err := sa.getSessionMessages(ctx, updated)
	require.NoError(t, err)
	require.True(t, view[0].IsSummaryMessage)
	require.Equal(t, message.User, view[0].Role)
	require.Contains(t, view[0].Content().Text, "the new checkpoint")
	require.Contains(t, view[0].Content().Text, `<compaction_info replaced_messages=`)
	require.NotContains(t, view[0].Content().Text, "Full text of the replaced region",
		"no pointer is promised when no transcript was written")

	// The most recent turn is present character for character, not described.
	last := view[len(view)-1]
	require.Equal(t, message.Assistant, last.Role)
	require.Contains(t, last.Content().Text, "assistant turn 7 "+strings.Repeat("x", 4))
}

func TestSummarizeMergesThePreviousCheckpoint(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "checkpoint one"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 8, 5_000)
	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", fantasy.ProviderOptions{}, nil))

	// Grow the session and compact again.
	seedSizedTurns(t, env, sess.ID, 2, 5_000)
	model.text = "checkpoint two"
	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", fantasy.ProviderOptions{}, nil))

	require.Len(t, model.calls, 2)
	require.Contains(t, model.calls[1], "<previous_checkpoint>",
		"an existing checkpoint is merged, not compressed a second time")
	require.Contains(t, model.calls[1], "checkpoint one")
	require.NotContains(t, model.calls[1], "<compaction_info",
		"generated bookkeeping is not fed back to the model as prose")
}

func TestSummarizeOnAnEmptySessionDoesNothing(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "should never run"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", fantasy.ProviderOptions{}, nil))
	require.Empty(t, model.calls)

	updated, err := env.sessions.Get(ctx, sess.ID)
	require.NoError(t, err)
	require.Empty(t, updated.SummaryMessageID)
	require.Empty(t, updated.SummaryCutMessageID)
}

func TestCompactionTranscriptDirFollowsTheDataDirectory(t *testing.T) {
	env := testEnv(t)
	sa := testSessionAgent(env, nil, nil, "test prompt").(*sessionAgent)

	// Tests build the agent without a config store, which means nowhere to
	// keep displaced transcript.
	require.Empty(t, sa.compactionTranscriptDir())
	require.Equal(t, filepath.Join("/data", "compaction"), compaction.TranscriptDir("/data"))
	require.Empty(t, compaction.TranscriptDir(""))
}

func TestSummarizeAppliesUserInstructions(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the checkpoint"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 8, 5_000)

	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "focus on the failing tests", fantasy.ProviderOptions{}, nil))

	require.Len(t, model.calls, 1)
	require.Contains(t, model.calls[0], "<instructions>")
	require.Contains(t, model.calls[0], "focus on the failing tests")
	require.NotContains(t, model.calls[0], "<previous_checkpoint>", "there is no checkpoint to merge yet")
}

// seedToolTurn creates one user turn whose tool call returns a blob of roughly
// tokens tokens, so pruning has something stale enough to be worth removing.
func seedToolTurn(t *testing.T, env fakeEnv, sessionID, label string, tokens int) {
	t.Helper()
	ctx := t.Context()
	call := "call-" + label

	_, err := env.messages.Create(ctx, sessionID, message.CreateMessageParams{
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "read " + label}},
	})
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, sessionID, message.CreateMessageParams{
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.ToolCall{ID: call, Name: "view"}},
	})
	require.NoError(t, err)
	_, err = env.messages.Create(ctx, sessionID, message.CreateMessageParams{
		Role: message.Tool,
		Parts: []message.ContentPart{message.ToolResult{
			ToolCallID: call, Name: "view", Content: strings.Repeat("o", tokens*4),
		}},
	})
	require.NoError(t, err)
}

// TestSummarizeKeepsFullTextWhenItFits is half the design: a checkpoint is the
// last moment the text is in hand, so a region that still fits the request is
// summarized whole rather than from skeletons.
func TestSummarizeKeepsFullTextWhenItFits(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the checkpoint"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	seedToolTurn(t, env, sess.ID, "old", 60_000)
	seedSizedTurns(t, env, sess.ID, 2, 10)

	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", fantasy.ProviderOptions{}, nil))
	require.Len(t, model.calls, 1)
	require.Contains(t, model.calls[0], strings.Repeat("o", 4_000))
	require.NotContains(t, model.calls[0], "[tool output pruned:")
}

// TestSummarizeFallsBackToTheSentView covers the other half: a region no
// request can carry is truncated by some providers rather than rejected, which
// would write a checkpoint that never saw most of what it replaced. Pruning at
// least keeps the request honest about what is missing.
func TestSummarizeFallsBackToTheSentView(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the checkpoint"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	seedToolTurn(t, env, sess.ID, "ancient", 300_000)
	seedSizedTurns(t, env, sess.ID, 2, 10)

	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", fantasy.ProviderOptions{}, nil))
	require.Len(t, model.calls, 1)
	require.Contains(t, model.calls[0], "[tool output pruned: view")
	require.NotContains(t, model.calls[0], strings.Repeat("o", 4_000))
}

func TestBuildSummaryPromptOrdersItsSections(t *testing.T) {
	t.Parallel()

	out := buildSummaryPrompt(
		[]session.Todo{{Content: "ship it", Status: session.TodoStatusPending}},
		"focus on the failing tests",
		"earlier work",
		"/data/compaction/sess/1-checkpoint.txt",
		"",
	)

	instructions := strings.Index(out, "<instructions>")
	previous := strings.Index(out, "<previous_checkpoint>")
	todos := strings.Index(out, "## Current Todo List")
	pointer := strings.Index(out, "/data/compaction/sess/1-checkpoint.txt")
	require.Less(t, instructions, previous, "the user's emphasis leads")
	require.Less(t, previous, todos, "the merged checkpoint precedes the task list")
	require.Less(t, todos, pointer, "the recovery pointer is last")
	require.Contains(t, out, "ship it")

	// Every block is optional and independent.
	bare := buildSummaryPrompt(nil, "", "", "", "")
	require.NotContains(t, bare, "<instructions>")
	require.NotContains(t, bare, "<previous_checkpoint>")
	require.NotContains(t, bare, "Current Todo List")
	require.Equal(t, "Write the checkpoint for the conversation above.", bare)
}

// A region too large for the request is summarized from its pruned view, but
// the transcript the checkpoint points to keeps the output pruning hid: that
// is where the checkpoint sends the model to look it up.
func TestSummarizeKeepsPrunedOutputInTheTranscript(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the checkpoint"}
	dataDir := t.TempDir()
	small := Model{Model: model, CatwalkCfg: catwalk.Model{ContextWindow: 40_000, DefaultMaxTokens: 4_000}}
	sa := NewSessionAgent(SessionAgentOptions{
		MCP:      mcp.NewManager(nil),
		Models:   fixedModels(small, small),
		Sessions: env.sessions,
		Messages: env.messages,
		Cfg: config.NewTestStore(&config.Config{
			Options:   &config.Options{DataDirectory: dataDir},
			Providers: csync.NewMap[string, config.ProviderConfig](),
		}),
	}).(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	for i := range 12 {
		id := fmt.Sprintf("call-%d", i)
		for _, params := range []message.CreateMessageParams{
			{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: fmt.Sprintf("read file %d", i)}}},
			{Role: message.Assistant, Parts: []message.ContentPart{message.ToolCall{ID: id, Name: "view", Finished: true}}},
			{Role: message.Tool, Parts: []message.ContentPart{message.ToolResult{
				ToolCallID: id, Name: "view",
				Content: fmt.Sprintf("output-marker-%d %s", i, strings.Repeat("o", 4_000*4)),
			}}},
		} {
			_, err := env.messages.Create(ctx, sess.ID, params)
			require.NoError(t, err)
		}
	}

	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", fantasy.ProviderOptions{}, nil))
	require.Len(t, model.calls, 1)
	require.NotContains(t, model.calls[0], "output-marker-0", "the request carries the pruned view")

	files, err := filepath.Glob(filepath.Join(compaction.TranscriptDir(dataDir), "*", "*.txt"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	transcript, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.Contains(t, string(transcript), "output-marker-0", "the transcript keeps what pruning hid")
}

// Anthropic binds signed thinking to the system prompt and tools it was
// written under. The checkpoint request has its own prompt and no tools, so
// replaying those blocks failed every compaction of a thinking session.
func TestSummarizeDropsSignedThinking(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the checkpoint"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	for _, params := range []message.CreateMessageParams{
		{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "first question"}}},
		{Role: message.Assistant, Parts: []message.ContentPart{
			message.ReasoningContent{Thinking: "signed thought", Signature: "sig-1"},
			message.TextContent{Text: "first answer"},
		}},
		{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "second question"}}},
		{Role: message.Assistant, Parts: []message.ContentPart{
			message.ReasoningContent{Thinking: "interrupted thought", Signature: "sig-2"},
		}},
		{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "third question"}}},
		{Role: message.Assistant, Parts: []message.ContentPart{
			message.ReasoningContent{Thinking: "unsigned thought"},
			message.TextContent{Text: "third answer"},
		}},
	} {
		_, err := env.messages.Create(ctx, sess.ID, params)
		require.NoError(t, err)
	}

	effort := anthropic.EffortHigh
	opts := fantasy.ProviderOptions{anthropic.Name: &anthropic.ProviderOptions{
		Effort:   &effort,
		Thinking: &anthropic.ThinkingProviderOption{BudgetTokens: 2_000},
	}}
	require.NoError(t, sa.Summarize(ctx, sess.ID, sa.Model(), "", opts, nil))

	require.Len(t, model.sent, 1)
	var reasoning []string
	for _, msg := range model.sent[0].Prompt {
		require.NotEmpty(t, msg.Content, "a message left empty by the strip is dropped, not sent bare")
		for _, part := range msg.Content {
			if r, ok := fantasy.AsMessagePart[fantasy.ReasoningPart](part); ok {
				require.Nil(t, anthropic.GetReasoningMetadata(r.ProviderOptions), "signed thinking must not reach the summarizer")
				reasoning = append(reasoning, r.Text)
			}
		}
	}
	require.Equal(t, []string{"unsigned thought"}, reasoning, "unsigned reasoning, which some providers require, is kept")
	require.Contains(t, model.calls[0], "first answer", "what the thinking led to is still summarized")

	sent, ok := model.sent[0].ProviderOptions[anthropic.Name].(*anthropic.ProviderOptions)
	require.True(t, ok)
	require.Nil(t, sent.Effort, "a checkpoint is written without thinking")
	require.Nil(t, sent.Thinking, "a checkpoint is written without thinking")
	caller := opts[anthropic.Name].(*anthropic.ProviderOptions)
	require.NotNil(t, caller.Effort, "the caller's options are not mutated")
	require.NotNil(t, caller.Thinking, "the caller's options are not mutated")
}

func TestCheckpointLengthNoteFollowsTheBudget(t *testing.T) {
	t.Parallel()
	require.Contains(t, checkpointLengthNote(compaction.MaxCheckpointTokens), "at most 1638 words")
	require.Contains(t, checkpointLengthNote(compaction.MinCheckpointTokens/2), "at most 102 words")
}

// thinksFirst spends thinking tokens before its answer, and is cut off at
// max_tokens like a provider would.
type thinksFirst struct {
	finishStreamModel
	thinking, answer int64
}

func (m *thinksFirst) Stream(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	room := max(0, *call.MaxOutputTokens-m.thinking)
	reason := fantasy.FinishReasonStop
	if room < m.answer {
		reason = fantasy.FinishReasonLength
	}
	return func(yield func(fantasy.StreamPart) bool) {
		_ = yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t"}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t", Delta: strings.Repeat("word", int(min(room, m.answer)))}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t"}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: reason})
	}, nil
}

// Thinking counts against max_tokens, and must not leave the summary cut off.
func TestSummarizeLeavesRoomForThinking(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := &thinksFirst{thinking: 8_000, answer: 4_000}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	sess, err := env.sessions.Create(t.Context(), "test")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 8, 5_000)
	large := sa.Model()
	large.CatwalkCfg.DefaultMaxTokens = 0 // Local servers often report none.

	require.NoError(t, sa.Summarize(t.Context(), sess.ID, large, "", fantasy.ProviderOptions{}, nil))
	updated, err := env.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	summary, err := env.messages.Get(t.Context(), updated.SummaryMessageID)
	require.NoError(t, err)
	require.Equal(t, message.FinishReasonEndTurn, summary.FinishReason())
}

func TestSummarizeOutputLimits(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		configured, byDefault int64
		thinking              catwalk.Thinking
		request               int64
		words                 string
	}{
		"half for thinking":          {byDefault: 6_000, request: 6_000, words: "at most 600 words"},
		"cannot think":               {byDefault: 6_000, thinking: catwalk.ThinkingNever, request: 6_000, words: "at most 1200 words"},
		"a higher configured limit":  {configured: 12_000, byDefault: 4_000, request: 12_000, words: "at most 1200 words"},
		"a low limit is for replies": {configured: 2_000, byDefault: 64_000, request: 16_384, words: "at most 1638 words"},
		"only a configured limit":    {configured: 6_000, request: 6_000, words: "at most 600 words"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			model := &recordingModel{text: "the checkpoint"}
			sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
			sess, err := env.sessions.Create(t.Context(), "test")
			require.NoError(t, err)
			seedSizedTurns(t, env, sess.ID, 8, 5_000)
			large := sa.Model()
			large.ModelCfg.MaxTokens, large.CatwalkCfg.DefaultMaxTokens = tc.configured, tc.byDefault
			large.CatwalkCfg.Reasoning.Thinking = tc.thinking

			require.NoError(t, sa.Summarize(t.Context(), sess.ID, large, "", fantasy.ProviderOptions{}, nil))
			require.Equal(t, tc.request, model.maxOutput[0])
			require.Contains(t, model.calls[0], tc.words)
		})
	}
}

// strictWindow rejects a request that does not fit its window, counting
// denser text than Crush estimates.
type strictWindow struct {
	recordingModel
	window        int64
	charsPerToken float64
}

func (m *strictWindow) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	var chars int
	for _, msg := range call.Prompt {
		for _, part := range msg.Content {
			if text, ok := part.(fantasy.TextPart); ok {
				chars += len(text.Text)
			}
		}
	}
	if total := int64(float64(chars)/m.charsPerToken) + *call.MaxOutputTokens; total > m.window {
		return nil, &fantasy.ProviderError{StatusCode: http.StatusBadRequest, Message: fmt.Sprintf("%d tokens do not fit", total)}
	}
	return m.recordingModel.Stream(ctx, call)
}

func TestSummarizeFitsSmallWindows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		window        int64
		charsPerToken float64
	}{{32_000, 4}, {32_000, 3.5}, {40_960, 3.5}, {40_960, 3.3}, {65_536, 3.3}, {65_536, 3}, {128_000, 3}} {
		t.Run(fmt.Sprintf("%d at %.1f", tc.window, tc.charsPerToken), func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			model := &strictWindow{recordingModel: recordingModel{text: "the checkpoint"}, window: tc.window, charsPerToken: tc.charsPerToken}
			sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
			sess, err := env.sessions.Create(t.Context(), "test")
			require.NoError(t, err)
			// About as full as when compaction starts on its own.
			seedSizedTurns(t, env, sess.ID, 16, int(float64(tc.window)*0.78/32))
			large := sa.Model()
			large.CatwalkCfg.ContextWindow, large.CatwalkCfg.DefaultMaxTokens = tc.window, 0
			require.NoError(t, sa.Summarize(t.Context(), sess.ID, large, "", fantasy.ProviderOptions{}, nil))
		})
	}
}
