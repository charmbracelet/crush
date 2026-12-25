package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func addTestCard(t *testing.T, env fakeEnv, sessionID, data, tell string) message.Message {
	t.Helper()
	raw, err := json.Marshal(data)
	require.NoError(t, err)
	msg, err := env.messages.Create(t.Context(), sessionID, message.CreateMessageParams{
		Role:  message.Plugin,
		Parts: []message.ContentPart{message.Card{Kind: "test/note", Data: raw, Tell: tell}},
	})
	require.NoError(t, err)
	return msg
}

// requireValidCardPrompt fails if a provider would turn the request down because
// of a card.
func requireValidCardPrompt(t *testing.T, prompt fantasy.Prompt) {
	t.Helper()
	for i, msg := range prompt {
		require.NotEmpty(t, msg.Content, "message %d (%s) is empty", i, msg.Role)
		if hasToolCall(msg) {
			require.Equal(t, fantasy.MessageRoleTool, prompt[i+1].Role, "a call must be followed by its result")
		}
	}
}

func TestModelHearsOfCardsWithTheNextPrompt(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := &repeatedCompactionModel{finishStreamModel: finishStreamModel{text: "done"}, limit: 1, inputTokens: 10}
	recorder := &cardRecorder{LanguageModel: model}
	sess, err := env.sessions.Create(t.Context(), DefaultSessionName)
	require.NoError(t, err)
	// The model calls this once, in the first turn.
	probe := fantasy.NewAgentTool("probe", "Adds a card.", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		addTestCard(t, env, sess.ID, "data-during", "told-during")
		return fantasy.NewTextResponse("ok"), nil
	})
	agent := testSessionAgent(env, recorder, &finishStreamModel{text: "title"}, "system", probe)
	run := func(prompt string) fantasy.Prompt {
		t.Helper()
		_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: prompt})
		require.NoError(t, err)
		sent := recorder.prompts[len(recorder.prompts)-1]
		requireValidCardPrompt(t, sent)
		return sent
	}
	count := func(prompt fantasy.Prompt, text string) int { return strings.Count(cardPromptText(prompt), text) }

	before := addTestCard(t, env, sess.ID, "data-before", "told-before")
	addTestCard(t, env, sess.ID, "data-silent", "")
	first := run("one")
	require.Equal(t, 1, count(first, "told-before"))
	require.Zero(t, count(first, "told-during"), "the turn goes on without the card it did not start with")
	require.Eventually(t, func() bool {
		sess, err := env.sessions.Get(t.Context(), sess.ID)
		return err == nil && sess.Title == "title"
	}, 30*time.Second, 5*time.Millisecond, "the first prompt still gives the session its title")

	second := run("two")
	require.Equal(t, 1, count(second, "told-before"))
	require.Equal(t, 1, count(second, "told-during"))
	require.Contains(t, cardPromptText(second[len(second)-1:]), "told-during", "it comes with the prompt")
	require.Equal(t, cardPromptText(first), cardPromptText(second[:len(first)]), "the history is what the model saw")

	// What the model has heard it does not forget, or its history changes.
	require.NoError(t, env.messages.Delete(t.Context(), before.ID))
	third := run("three")
	require.Equal(t, cardPromptText(second), cardPromptText(third[:len(second)]))
	for _, sent := range recorder.prompts {
		require.Zero(t, count(sent, "data-"), "the data is for the user only")
	}
}

func TestCheckpointLeavesCardsOut(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := &recordingModel{text: "the checkpoint"}
	sa := testSessionAgent(env, model, nil, "system").(*sessionAgent)
	summarize := func(sessionID string) {
		t.Helper()
		require.NoError(t, sa.Summarize(t.Context(), sessionID, sa.Model(), "", fantasy.ProviderOptions{}, nil))
	}

	cardsOnly, err := env.sessions.Create(t.Context(), "cards only")
	require.NoError(t, err)
	addTestCard(t, env, cardsOnly.ID, "data", "told")
	summarize(cardsOnly.ID)
	require.Empty(t, model.calls, "there is nothing to summarize")

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 1, 10)
	addTestCard(t, env, sess.ID, "data", "told")
	summarize(sess.ID)
	require.Len(t, model.calls, 1)
	require.NotContains(t, model.calls[0], "data")
	require.NotContains(t, model.calls[0], "told")

	// The checkpoint took the place of all messages. The card is behind it,
	// and the model has yet to hear of it.
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "go on"})
	require.NoError(t, err)
	last := cardPromptText(model.sent[len(model.sent)-1].Prompt)
	require.Contains(t, last, "the checkpoint")
	require.Equal(t, 1, strings.Count(last, "told"))
}

func TestObserverLeavesCardsOut(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	observer := &recordingModel{text: "[]"}
	sa := testSessionAgent(env, nil, observer, "system").(*sessionAgent)
	sa.ledger, sa.observeMemory = env.ledger, true

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 1, 2_000)
	card := addTestCard(t, env, sess.ID, "data", "told")
	require.NoError(t, sa.distill(t.Context(), sess.ID))
	require.Len(t, observer.calls, 1)
	require.NotContains(t, observer.calls[0], card.ID)

	led, err := env.ledger.Ledger(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Len(t, led.Entries, 1)
	require.Len(t, led.Entries[0].Sources, 2, "the plugin may remove the card")
}

func TestCardNotes(t *testing.T) {
	t.Parallel()
	card := func(tell string) message.Message {
		return message.Message{Role: message.Plugin, Parts: []message.ContentPart{message.Card{Tell: tell}}}
	}
	prompt := func(notes ...string) message.Message {
		return message.Message{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "a", Context: notesPrompt(notes)}}}
	}
	for name, tc := range map[string]struct {
		msgs []message.Message
		want []string
	}{
		"none":             {nil, nil},
		"silent":           {[]message.Message{card("")}, nil},
		"in order":         {[]message.Message{card("a"), prompt(), card(""), card("b")}, []string{"a", "b"}},
		"heard":            {[]message.Message{card("a"), prompt("note", "a", "more\nnotes"), card("b")}, []string{"b"}},
		"heard, and again": {[]message.Message{card("a"), prompt("a"), card("a")}, []string{"a"}},
		"part of a word":   {[]message.Message{card("a"), prompt("a note")}, []string{"a"}},
	} {
		require.Equal(t, tc.want, cardNotes(tc.msgs), name)
	}

	// A checkpoint that fails leaves the note and the card, which is one
	// thing to hear and not two.
	a := &sessionAgent{notes: csync.NewMap[string, []string]()}
	msgs := []message.Message{prompt(), card("a")}
	for range 2 {
		require.Len(t, a.setCardsAside("s", append([]message.Message(nil), msgs...)), 1)
	}
	a.AddNote("s", "b")
	require.Equal(t, []string{"a", "b"}, a.pendingNotes("s", msgs))
}

// cardRecorder keeps the prompts that reach a model.
type cardRecorder struct {
	fantasy.LanguageModel
	prompts []fantasy.Prompt
}

func (r *cardRecorder) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	r.prompts = append(r.prompts, call.Prompt)
	return r.LanguageModel.Stream(ctx, call)
}

// cardPromptText is all text of a prompt, by role.
func cardPromptText(prompt fantasy.Prompt) string {
	var b strings.Builder
	for _, msg := range prompt {
		b.WriteString(string(msg.Role) + ": ")
		for _, part := range msg.Content {
			if text, ok := fantasy.AsMessagePart[fantasy.TextPart](part); ok {
				b.WriteString(text.Text)
			} else {
				b.WriteString(string(part.GetType()))
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}
