package agent

import (
	"context"
	"io"
	"iter"
	"net/http"
	"strings"
	"testing"
	"unicode"

	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/api/generatecontent"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// finishTurn scripts a text reply ending with reason, which the provider
// called raw. fantasytest.Turn cannot set the raw reason, so the
// uncategorized finish is scripted as raw events instead.
func finishTurn(text string, reason fantasy.FinishReason, raw string) fantasytest.Turn {
	if reason != fantasy.FinishUnknown {
		return fantasytest.Turn{Parts: []fantasy.Part{fantasy.TextPart(text)}, Finish: reason}
	}
	return fantasytest.Turn{Events: []fantasy.Event{
		{Kind: fantasy.EventStart, Info: &fantasy.ResponseInfo{ID: "fake-1"}},
		{Kind: fantasy.EventPartStart, Index: 0, Part: &fantasy.Part{Kind: fantasy.PartText}},
		{Kind: fantasy.EventTextDelta, Index: 0, Delta: text},
		{Kind: fantasy.EventPartEnd, Index: 0, Part: &fantasy.Part{Kind: fantasy.PartText, Text: text}},
		{Kind: fantasy.EventFinish, Finish: fantasy.FinishUnknown, Info: &fantasy.ResponseInfo{FinishRaw: raw}},
	}}
}

func finishModel(text string, reason fantasy.FinishReason, raw string) *fantasytest.Fake {
	return &fantasytest.Fake{Reply: func(context.Context, int, *fantasy.Request) fantasytest.Turn {
		return finishTurn(text, reason, raw)
	}}
}

// TestSummarizeAdoptsOnlyUsableSummaries covers the compaction path: a summary
// that failed or has no text is kept for diagnosis but never replaces the
// conversation or reaches the model, while one cut off by the token limit is
// adopted under its real finish reason.
func TestSummarizeAdoptsOnlyUsableSummaries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		text    string
		reason  fantasy.FinishReason
		raw     string
		want    message.FinishReason
		adopted bool
	}{
		{"complete", "NEW_SUMMARY", fantasy.FinishStop, "", message.FinishReasonEndTurn, true},
		{"truncated with text", "NEW_SUMMARY", fantasy.FinishLength, "", message.FinishReasonMaxTokens, true},
		{"truncated and empty", "", fantasy.FinishLength, "", message.FinishReasonError, false},
		{"complete but blank", " \n", fantasy.FinishStop, "", message.FinishReasonError, false},
		{"the provider's own stop", "NEW_SUMMARY", fantasy.FinishUnknown, "eos_token", message.FinishReasonEndTurn, true},
		{"unnamed stop", "NEW_SUMMARY", fantasy.FinishUnknown, "", message.FinishReasonEndTurn, true},
		{"the provider's own stop and empty", "", fantasy.FinishUnknown, "eos_token", message.FinishReasonError, false},
		{"error", "NEW_SUMMARY", fantasy.FinishUnknown, "error", message.FinishReasonError, false},
		{"failed", "NEW_SUMMARY", fantasy.FinishUnknown, "failed", message.FinishReasonError, false},
		{"out of resources", "NEW_SUMMARY", fantasy.FinishUnknown, "insufficient_system_resource", message.FinishReasonError, false},
		{"refused", "NEW_SUMMARY", fantasy.FinishContentFilter, "", message.FinishReasonContentFilter, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			good := &recordingModel{text: "PRIOR_SUMMARY"}
			sa := testSessionAgent(env, good, textModel("title"), "system").(*sessionAgent)
			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			seedSizedTurns(t, env, sess.ID, 8, 5_000)
			require.NoError(t, sa.Summarize(t.Context(), sess.ID, sa.Model(), "", ProviderOptions{}, nil))
			before, err := env.sessions.Get(t.Context(), sess.ID)
			require.NoError(t, err)
			seedSizedTurns(t, env, sess.ID, 2, 5_000)

			model := sa.Model()
			model.Model = finishModel(tc.text, tc.reason, tc.raw)
			err = sa.Summarize(t.Context(), sess.ID, model, "", ProviderOptions{}, nil)
			if tc.adopted {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrSummaryFailed)
			}

			msgs, err := env.messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			summary := msgs[len(msgs)-1]
			require.True(t, summary.IsSummaryMessage)
			require.Equal(t, tc.want, summary.FinishReason())

			after, err := env.sessions.Get(t.Context(), sess.ID)
			require.NoError(t, err)
			require.Equal(t, tc.adopted, after.SummaryMessageID == summary.ID)
			if !tc.adopted {
				require.Equal(t, before.SummaryMessageID, after.SummaryMessageID)
			}

			_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "next"})
			require.NoError(t, err)
			next := good.calls[len(good.calls)-1]
			require.Equal(t, tc.adopted, strings.Contains(next, "NEW_SUMMARY"))
			require.Equal(t, !tc.adopted, strings.Contains(next, "PRIOR_SUMMARY"))
		})
	}
}

// TestFailedSummaryIsBilled checks that a refused summary still costs what the
// provider charged for it.
func TestFailedSummaryIsBilled(t *testing.T) {
	t.Parallel()
	sa, env, sid, _ := newLeaseTestAgent(t, &scriptedModel{summary: func(ctx context.Context) iter.Seq2[fantasy.Event, error] {
		return fantasytest.Turn{Usage: fantasy.Usage{InputTokens: 1_000_000}}.Seq(ctx, "", "", 0)
	}})
	seedSizedTurns(t, env, sid, 6, 5_000)

	require.ErrorIs(t, sa.Summarize(t.Context(), sid, pricedModel(sa), "", ProviderOptions{}, nil), ErrSummaryFailed)
	sess, err := env.sessions.Get(t.Context(), sid)
	require.NoError(t, err)
	require.InDelta(t, 1, sess.Cost, 1e-9)
}

// TestFinishReasonMapping locks in the step-finish mapping: the upstream
// finish reason must land on the assistant message, abnormal finishes must
// not be retried, provider-side early stops must surface as an error finish
// with banner copy rather than a turn that looks like it completed normally,
// and a provider's own name for a stop must end the turn without one.
func TestFinishReasonMapping(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		reason      fantasy.FinishReason
		raw         string
		want        message.FinishReason
		wantDetails string
	}{
		{"length maps to max_tokens", fantasy.FinishLength, "", message.FinishReasonMaxTokens, ""},
		{"unnamed stop maps to end_turn", fantasy.FinishUnknown, "", message.FinishReasonEndTurn, ""},
		{"eos_token maps to end_turn", fantasy.FinishUnknown, "eos_token", message.FinishReasonEndTurn, ""},
		{"pause_turn maps to end_turn", fantasy.FinishUnknown, "pause_turn", message.FinishReasonEndTurn, ""},
		{"unrecognized stop maps to end_turn", fantasy.FinishUnknown, "weird", message.FinishReasonEndTurn, ""},
		{"error maps to error", fantasy.FinishUnknown, "error", message.FinishReasonError, "(finish_reason=error)"},
		{"unknown names the provider's reason", fantasy.FinishUnknown, "network_error", message.FinishReasonError, "(finish_reason=network_error)"},
		{"UNEXPECTED_TOOL_CALL maps to error", fantasy.FinishUnknown, "UNEXPECTED_TOOL_CALL", message.FinishReasonError, "(finish_reason=UNEXPECTED_TOOL_CALL)"},
		{"TOO_MANY_TOOL_CALLS maps to error", fantasy.FinishUnknown, "TOO_MANY_TOOL_CALLS", message.FinishReasonError, "(finish_reason=TOO_MANY_TOOL_CALLS)"},
		{"MISSING_THOUGHT_SIGNATURE maps to error", fantasy.FinishUnknown, "MISSING_THOUGHT_SIGNATURE", message.FinishReasonError, "(finish_reason=MISSING_THOUGHT_SIGNATURE)"},
		{"canceled maps to error", fantasy.FinishUnknown, "canceled", message.FinishReasonError, "(finish_reason=canceled)"},
		{"stop maps to end_turn", fantasy.FinishStop, "", message.FinishReasonEndTurn, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			large := finishModel("partial", tc.reason, tc.raw)
			small := textModel("title")
			sa := testSessionAgent(env, large, small, "system")

			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
			require.NoError(t, err,
				"an abnormal finish is a completed turn, not a stream error")

			msgs, err := env.messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			var asst *message.Message
			for i := range msgs {
				if msgs[i].Role == message.Assistant {
					asst = &msgs[i]
				}
			}
			require.NotNil(t, asst, "the turn must persist an assistant message")

			finish := asst.FinishPart()
			require.NotNil(t, finish)
			require.Equal(t, tc.want, finish.Reason)
			require.Equal(t, "partial", asst.Content().Text,
				"streamed content up to the early stop is kept")
			require.Len(t, large.Requests(), 1,
				"an abnormal finish is not retried")
			if tc.wantDetails != "" {
				require.NotEmpty(t, finish.Message,
					"error-like finishes carry a banner title")
				require.Contains(t, finish.Details, tc.wantDetails,
					"error-like finishes carry banner details")
				require.Equal(t, -1, strings.IndexFunc(finish.Message+finish.Details, unicode.IsControl),
					"the banner is printable")
			} else {
				require.Empty(t, finish.Message, "no banner")
				require.Empty(t, finish.Details, "no banner")
			}
		})
	}
}

// TestGeminiFailedFinishWire reads Gemini's failed stops off the wire: a turn
// that ends on one is an error, not a completed answer. fantasy itself fails
// the stream of a missing thought signature.
func TestGeminiFailedFinishWire(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"UNEXPECTED_TOOL_CALL", "TOO_MANY_TOOL_CALLS", "MISSING_THOUGHT_SIGNATURE", "CANCELED"} {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			large := generatecontent.New("k")
			large.Transport.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				body := `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]},"finishReason":"` + raw + `"}]}` + "\n\n"
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    r,
				}, nil
			})}
			// The client needs a model id, which the test agent's lacks.
			model := testSessionAgent(env, large, textModel("title"), "system").Model()
			model.ModelCfg.Model = "gemini-4-neon"
			sa := NewSessionAgent(SessionAgentOptions{
				MCP:      mcp.NewManager(nil),
				Models:   fixedModels(model, model),
				Sessions: env.sessions,
				Messages: env.messages,
				Cfg:      testConfigStore(),
			})

			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
			if raw == "MISSING_THOUGHT_SIGNATURE" {
				require.Equal(t, fantasy.ErrReasoningRejected, fantasy.KindOf(err))
			} else {
				require.NoError(t, err)
			}

			msgs, err := env.messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			asst := msgs[len(msgs)-1]
			require.Equal(t, message.Assistant, asst.Role)
			require.Equal(t, "partial", asst.Content().Text)
			require.Equal(t, message.FinishReasonError, asst.FinishReason())
			if raw != "MISSING_THOUGHT_SIGNATURE" {
				require.Contains(t, asst.FinishPart().Details, raw)
			}
		})
	}
}
