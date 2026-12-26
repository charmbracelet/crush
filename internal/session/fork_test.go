package session

import (
	"testing"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

func TestFork(t *testing.T) {
	t.Parallel()
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	q := db.New(conn)
	svc, messages := NewService(q, conn), message.NewService(q)

	source, err := svc.Create(t.Context(), "Tea")
	require.NoError(t, err)
	var ids []string
	for i, text := range []string{"one", "two", "first checkpoint", "three", "second checkpoint", "four"} {
		role := message.User
		if i%2 == 1 {
			role = message.Assistant
		}
		msg, err := messages.Create(t.Context(), source.ID, message.CreateMessageParams{
			Role: role, Parts: []message.ContentPart{message.TextContent{Text: text, Context: "context of " + text}},
			Model: "large", ModelName: "Large", Provider: "demo", IsSummaryMessage: i == 2 || i == 4,
		})
		require.NoError(t, err)
		ids = append(ids, msg.ID)
	}
	// The copies are as old as the messages they are of.
	_, err = conn.ExecContext(t.Context(), `UPDATE messages SET created_at = created_at - 1000 + rowid * 10, finished_at = 7`)
	require.NoError(t, err)
	source.SummaryMessageID, source.SummaryCutMessageID = ids[4], ids[3]
	source.PrevSummaryMessageID, source.PrevSummaryCutMessageID = ids[2], ids[1]
	source.PromptTokens, source.CompletionTokens, source.Cost = 100, 20, 1.5
	source.Todos = []Todo{{Content: "brew", Status: TodoStatusPending}}
	source, err = svc.Save(t.Context(), source)
	require.NoError(t, err)
	before, err := messages.List(t.Context(), source.ID)
	require.NoError(t, err)

	events := svc.Subscribe(t.Context())
	fork := func(id, before string) (Session, []message.Message) {
		t.Helper()
		sess, err := svc.Fork(t.Context(), id, before)
		require.NoError(t, err)
		event := <-events
		require.Equal(t, pubsub.CreatedEvent, event.Type)
		require.Equal(t, sess, event.Payload)
		stored, err := svc.Get(t.Context(), sess.ID)
		require.NoError(t, err)
		require.Equal(t, sess, stored)
		msgs, err := messages.List(t.Context(), sess.ID)
		require.NoError(t, err)
		return sess, msgs
	}

	all, copies := fork(source.ID, "")
	require.Equal(t, "Tea (fork)", all.Title)
	require.Equal(t, int64(6), all.MessageCount)
	require.Equal(t, int64(100), all.PromptTokens)
	require.Equal(t, int64(20), all.CompletionTokens)
	require.Equal(t, source.Todos, all.Todos)
	require.Zero(t, all.Cost, "nothing was paid for twice")
	require.Len(t, copies, 6)
	for i := range copies {
		require.NotEqual(t, before[i].ID, copies[i].ID)
		same := copies[i]
		same.ID, same.SessionID = before[i].ID, before[i].SessionID
		require.Equal(t, before[i], same)
	}
	require.Equal(t, copies[4].ID, all.SummaryMessageID)
	require.Equal(t, copies[3].ID, all.SummaryCutMessageID)
	require.Equal(t, copies[2].ID, all.PrevSummaryMessageID)
	require.Equal(t, copies[1].ID, all.PrevSummaryCutMessageID)

	// From before the last checkpoint, the one before it is in force.
	some, copies := fork(source.ID, ids[4])
	require.Len(t, copies, 4)
	require.Equal(t, copies[2].ID, some.SummaryMessageID)
	require.Equal(t, copies[1].ID, some.SummaryCutMessageID)
	require.Empty(t, some.PrevSummaryMessageID)
	require.Empty(t, some.PrevSummaryCutMessageID)
	require.Zero(t, some.PromptTokens)
	require.Empty(t, some.Todos)

	few, copies := fork(source.ID, ids[2])
	require.Len(t, copies, 2)
	require.Empty(t, few.SummaryMessageID)

	none, copies := fork(source.ID, ids[0])
	require.Empty(t, copies)
	require.Zero(t, none.MessageCount)

	after, err := messages.List(t.Context(), source.ID)
	require.NoError(t, err)
	require.Equal(t, before, after)

	sessions, err := svc.List(t.Context())
	require.NoError(t, err)
	_, err = svc.Fork(t.Context(), "nope", "")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = svc.Fork(t.Context(), source.ID, "nope")
	require.EqualError(t, err, "there is no message nope in the session")
	left, err := svc.List(t.Context())
	require.NoError(t, err)
	require.Len(t, left, len(sessions), "a failed fork leaves nothing behind")
}
