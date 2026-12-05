package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func TestSummaryUsesSelectedModelOutputBudget(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name                                        string
		modelLimit, selectedLimit, extraLimit, want int64
	}{
		{name: "catalog default", modelLimit: 9000, want: 9000},
		{name: "selected override", modelLimit: 9000, selectedLimit: 11000, want: 11000},
		{name: "provider extra body override", modelLimit: 9000, selectedLimit: 11000, extraLimit: 14000, want: 14000},
		{name: "unknown leaves provider fallback", want: 4096},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var seen atomic.Int64
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					MaxTokens int64 `json:"max_tokens"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
					http.Error(w, "unexpected summary request", http.StatusBadRequest)
					return
				}
				seen.Store(body.MaxTokens)
				count.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				emit := func(kind, body string) { fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, body) }
				emit("message_start", `{"type":"message_start","message":{"id":"msg_summary","type":"message","role":"assistant","model":"claude-sonnet-4-20250514","content":[],"usage":{"input_tokens":4,"output_tokens":0}}}`)
				emit("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
				emit("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"fixture summary"}}`)
				emit("content_block_stop", `{"type":"content_block_stop","index":0}`)
				finish := "end_turn"
				if body.MaxTokens < 8000 {
					finish = "max_tokens"
				}
				emit("message_delta", fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":%q,"stop_sequence":null},"usage":{"output_tokens":1}}`, finish))
				emit("message_stop", `{"type":"message_stop"}`)
			}))
			defer srv.Close()

			ctx := t.Context()
			provider, err := anthropic.New(anthropic.WithAPIKey("local-fixture"), anthropic.WithBaseURL(srv.URL))
			require.NoError(t, err)
			model, err := provider.LanguageModel(ctx, "claude-sonnet-4-20250514")
			require.NoError(t, err)
			env := testEnv(t)
			agent := testSessionAgent(env, model, &finishStreamModel{text: "title"}, "system")
			sess, err := env.sessions.Create(ctx, "session")
			require.NoError(t, err)
			_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
				Role:  message.User,
				Parts: []message.ContentPart{message.TextContent{Text: "work to summarize"}},
			})
			require.NoError(t, err)
			selected := agent.Model()
			selected.CatwalkCfg.DefaultMaxTokens = tt.modelLimit
			selected.ModelCfg.MaxTokens = tt.selectedLimit
			var opts fantasy.ProviderOptions
			if tt.extraLimit > 0 {
				opts = fantasy.ProviderOptions{
					anthropic.Name: &anthropic.ProviderOptions{ExtraBody: map[string]any{"max_tokens": tt.extraLimit}},
				}
			}

			require.NoError(t, agent.Summarize(ctx, sess.ID, selected, opts, nil))
			require.EqualValues(t, 1, count.Load())
			require.Equal(t, tt.want, seen.Load())
			msgs, err := env.messages.List(ctx, sess.ID)
			require.NoError(t, err)
			var summary *message.Message
			for i := range msgs {
				if msgs[i].IsSummaryMessage {
					summary = &msgs[i]
				}
			}
			require.NotNil(t, summary)
			if tt.want < 8000 {
				require.Equal(t, message.FinishReasonMaxTokens, summary.FinishReason())
			} else {
				require.NotEqual(t, message.FinishReasonMaxTokens, summary.FinishReason())
			}
		})
	}
}
