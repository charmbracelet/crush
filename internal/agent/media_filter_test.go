package agent

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/api/messages"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// audioHistory is a stored session holding an attached recording and audio a
// tool returned.
func audioHistory() []fantasy.Message {
	history, _ := (&sessionAgent{}).preparePrompt([]message.Message{
		{Role: message.User, Parts: []message.ContentPart{
			message.TextContent{Text: "listen"},
			message.BinaryContent{Path: "a.mp3", MIMEType: "audio/mpeg", Data: []byte("mp3")},
		}},
		{Role: message.Assistant, Parts: []message.ContentPart{
			message.ToolCall{ID: "c1", Name: "mcp_speak", Input: "{}", Finished: true},
		}},
		{Role: message.Tool, Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "c1", Name: "mcp_speak", MIMEType: "audio/wav", Data: base64.StdEncoding.EncodeToString([]byte("wav"))},
		}},
	}, true, true)
	return history
}

// A built model has to replace what its API cannot read, or one stored file
// fails every later request of the session, compaction included.
func TestUnsupportedMediaIsReplacedOnTheWire(t *testing.T) {
	t.Parallel()
	for name, providerCfg := range map[string]config.ProviderConfig{
		"messages":  {ID: "anthropic", Type: catwalk.TypeMessages, APIKey: "k"},
		"responses": {ID: "openai", Type: catwalk.TypeResponses, APIKey: "k"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			providerCfg.Models = []catwalk.Model{{ID: "m"}}
			c := &coordinator{cfg: config.NewTestStore(&config.Config{
				Options:   &config.Options{},
				Providers: csync.NewMapFrom(map[string]config.ProviderConfig{providerCfg.ID: providerCfg}),
			})}
			model, err := c.buildModelFromSelection(t.Context(), config.SelectedModel{Provider: providerCfg.ID, Model: "m"}, false)
			require.NoError(t, err)

			req := &fantasy.Request{Model: "m", MaxTokens: 8000, Messages: audioHistory()}
			before := req.Clone()
			raw, err := json.Marshal(sendRequest(t, model.Model, req).body)
			require.NoError(t, err)
			for _, mediaType := range []string{"audio/mpeg", "audio/wav"} {
				require.Contains(t, string(raw), "[A "+mediaType+" file is omitted here")
			}
			require.NotContains(t, string(raw), base64.StdEncoding.EncodeToString([]byte("mp3")))
			require.NotContains(t, string(raw), base64.StdEncoding.EncodeToString([]byte("wav")))
			require.Equal(t, before.Messages, req.Messages, "the caller's history is not changed")
		})
	}
}

func TestSupportedMediaIsKept(t *testing.T) {
	t.Parallel()
	req := &fantasy.Request{Messages: []fantasy.Message{{Role: fantasy.RoleUser, Parts: []fantasy.Part{
		fantasy.FilePart("image/png", []byte("png")),
		fantasy.FilePart("application/pdf", []byte("pdf")),
	}}}}
	require.Same(t, req, withoutUnsupportedMedia(req, messages.API))

	audio := &fantasy.Request{Messages: audioHistory()}
	require.Same(t, audio, withoutUnsupportedMedia(audio, "chatcompletions"), "it takes wav and mp3")
	require.Same(t, audio, withoutUnsupportedMedia(audio, "generatecontent"))
}
