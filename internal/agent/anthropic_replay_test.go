package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"github.com/stretchr/testify/require"
)

func TestRun_ReplaysAnthropicReasoningBlocksAfterResume(t *testing.T) {
	t.Parallel()

	type block struct {
		Type      string `json:"type"`
		Thinking  string `json:"thinking,omitempty"`
		Signature string `json:"signature,omitempty"`
		Data      string `json:"data,omitempty"`
		Text      string `json:"text,omitempty"`
		ID        string `json:"id,omitempty"`
		Name      string `json:"name,omitempty"`
	}
	type request struct {
		Messages []struct {
			Role    string  `json:"role"`
			Content []block `json:"content"`
		} `json:"messages"`
	}

	for _, tc := range []struct {
		name    string
		blocks  []block
		toolUse bool
	}{
		{"redacted before text", []block{{Type: "redacted_thinking", Data: "fixture-A"}}, false},
		{"with tool call and no text", []block{{Type: "redacted_thinking", Data: "fixture-A"}}, true},
		{"interleaved", []block{
			{Type: "redacted_thinking", Data: "fixture-A"},
			{Type: "thinking", Thinking: "one", Signature: "sig-1"},
			{Type: "redacted_thinking", Data: "fixture-B"},
			{Type: "thinking", Thinking: "two", Signature: "sig-2"},
		}, false},
		{"signed control", []block{{Type: "thinking", Thinking: "old behavior", Signature: "one-sig"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := make(chan request, 3)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req request
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				hasAssistant := false
				for _, msg := range req.Messages {
					hasAssistant = hasAssistant || msg.Role == "assistant"
				}
				select {
				case calls <- req:
				default:
					http.Error(w, "unexpected extra request", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				event := func(name, data string) {
					fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
				}
				event("message_start", `{"type":"message_start","message":{"id":"msg_fixture","type":"message","role":"assistant","model":"claude-sonnet-4-20250514","content":[],"stop_reason":null,"usage":{"input_tokens":20,"output_tokens":1}}}`)
				var blocks []block
				if !hasAssistant {
					blocks = tc.blocks
				}
				for i, b := range blocks {
					if b.Type == "redacted_thinking" {
						def, _ := json.Marshal(b)
						event("content_block_start", fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":%s}`, i, def))
					} else {
						event("content_block_start", fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"thinking","thinking":""}}`, i))
						event("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"thinking_delta","thinking":%q}}`, i, b.Thinking))
						event("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"signature_delta","signature":%q}}`, i, b.Signature))
					}
					event("content_block_stop", fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, i))
				}
				if !hasAssistant && tc.toolUse {
					i := len(blocks)
					event("content_block_start", fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"tool_use","id":"toolu_fixture","name":"echo","input":{}}}`, i))
					event("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"input_json_delta","partial_json":"{}"}}`, i))
					event("content_block_stop", fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, i))
					event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":7}}`)
					event("message_stop", `{"type":"message_stop"}`)
					return
				}
				i := len(blocks)
				event("content_block_start", fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"text","text":""}}`, i))
				event("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"text_delta","text":"fixture answer"}}`, i))
				event("content_block_stop", fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, i))
				event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":7}}`)
				event("message_stop", `{"type":"message_stop"}`)
			}))
			defer srv.Close()
			p, err := anthropic.New(anthropic.WithBaseURL(srv.URL), anthropic.WithAPIKey("fixture"), anthropic.WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
			require.NoError(t, err)
			model, err := p.LanguageModel(t.Context(), "claude-sonnet-4-20250514")
			require.NoError(t, err)

			env := testEnv(t)
			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			small := &finishStreamModel{text: "title"}
			echo := fantasy.NewAgentTool("echo", "Return fixture text.",
				func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
					return fantasy.NewTextResponse("fixture tool result"), nil
				})
			a := testSessionAgent(env, model, small, "system", echo)
			_, err = a.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, RunID: "before", Prompt: "first turn"})
			require.NoError(t, err)
			<-calls
			if tc.toolUse {
				<-calls // continuation after running the fixture tool
			}
			require.NoError(t, env.messages.FlushAll(t.Context()))

			resumed := testSessionAgent(env, model, small, "system", echo)
			_, err = resumed.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, RunID: "resume", Prompt: "next turn"})
			require.NoError(t, err)
			replay := <-calls
			var got []block
			for _, msg := range replay.Messages {
				if msg.Role == "assistant" {
					got = msg.Content
					break
				}
			}
			want := append([]block{}, tc.blocks...)
			if tc.toolUse {
				want = append(want, block{Type: "tool_use", ID: "toolu_fixture", Name: "echo"})
			} else {
				want = append(want, block{Type: "text", Text: "fixture answer"})
			}
			require.Equal(t, want, got)
		})
	}
}
