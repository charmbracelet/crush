package db

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestUserMessagesUseRoleIndex pins why idx_messages_role_created_at exists:
// without it, listing user messages scans the whole table.
func TestUserMessagesUseRoleIndex(t *testing.T) {
	t.Parallel()

	conn, err := Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	got := queryPlan(t, conn,
		`SELECT * FROM messages WHERE role = 'user' ORDER BY created_at DESC`)
	require.Contains(t, got, "idx_messages_role_created_at",
		"listing user messages must use the role index, not walk the table")
	// role first, created_at second, so the rows arrive already ordered.
	require.NotContains(t, got, "TEMP B-TREE",
		"the index covers the ordering, so no sort should be needed")
}

// TestSessionMessagesUseSessionIndex pins that a session's last reply and
// its prompt history are found among that session's messages. Through the
// role index they would walk every message of that role in the database,
// newest first, which for a new session in a large database reads most of
// the file.
func TestSessionMessagesUseSessionIndex(t *testing.T) {
	t.Parallel()

	conn, err := Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	tx, err := conn.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	for s := range 20 {
		id := fmt.Sprintf("s%d", s)
		_, err := tx.ExecContext(t.Context(),
			`INSERT INTO sessions (id, title, created_at, updated_at) VALUES (?, ?, 0, 0)`, id, id)
		require.NoError(t, err)
		for m := range 100 {
			role := "user"
			if m%2 == 1 {
				role = "assistant"
			}
			_, err := tx.ExecContext(t.Context(),
				`INSERT INTO messages (id, session_id, role, parts, model, created_at, updated_at)
				 VALUES (?, ?, ?, '[{"type":"text","data":{"text":"hi"}}]', 'm', ?, ?)`,
				fmt.Sprintf("%s-%d", id, m), id, role, s*100+m, s*100+m)
			require.NoError(t, err)
		}
	}
	require.NoError(t, tx.Commit())
	// No ANALYZE: Crush never runs it, and without statistics SQLite takes
	// the role index as the more selective one.

	for name, query := range map[string]string{
		"GetLastAssistantMessageBySession": getLastAssistantMessageBySession,
		"ListUserMessagesBySession":        listUserMessagesBySession,
	} {
		got := queryPlan(t, conn, query, "s3")
		require.Contains(t, got, "idx_messages_session_created_at",
			"%s must look the session up through the session index", name)
		require.NotContains(t, got, "idx_messages_role_created_at",
			"%s: the role index walks every session's messages", name)
	}

	q := New(conn)
	msg, err := q.GetLastAssistantMessageBySession(t.Context(), "s3")
	require.NoError(t, err)
	require.Equal(t, "s3-99", msg.ID)
	history, err := q.ListUserMessagesBySession(t.Context(), "s3")
	require.NoError(t, err)
	require.Len(t, history, 50)
	require.Equal(t, "s3-98", history[0].ID)
	require.Equal(t, "s3-0", history[49].ID)
}

// TestUserMessagesSkipDamagedRows checks that one message that is not JSON
// does not take the whole prompt history with it.
func TestUserMessagesSkipDamagedRows(t *testing.T) {
	t.Parallel()

	conn, err := Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.ExecContext(t.Context(), `INSERT INTO sessions (id, title, created_at, updated_at) VALUES ('s', 's', 0, 0)`)
	require.NoError(t, err)
	for id, parts := range map[string]string{
		"good": `[{"type":"text","data":{"text":"hi"}}]`, "cut": `[{"type":"text","da`, "empty": "", "null": "null",
	} {
		_, err = conn.ExecContext(t.Context(),
			`INSERT INTO messages (id, session_id, role, parts, created_at, updated_at) VALUES (?, 's', 'user', ?, 0, 0)`, id, parts)
		require.NoError(t, err)
	}

	q := New(conn)
	session, err := q.ListUserMessagesBySession(t.Context(), "s")
	require.NoError(t, err)
	all, err := q.ListAllUserMessages(t.Context())
	require.NoError(t, err)
	for _, got := range [][]Message{session, all} {
		require.Len(t, got, 1)
		require.Equal(t, "good", got[0].ID)
	}
}

func queryPlan(t *testing.T, conn *sql.DB, query string, args ...any) string {
	t.Helper()

	rows, err := conn.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
	require.NoError(t, err)
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, notused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notused, &detail))
		plan.WriteString(detail)
		plan.WriteString("\n")
	}
	require.NoError(t, rows.Err())
	return plan.String()
}

// TestSessionMessagesAreReadInOrder pins that reading a session needs no
// sort. SQLite sorts whole rows in memory and its allocator keeps that memory,
// which for a long session was tens of megabytes.
func TestSessionMessagesAreReadInOrder(t *testing.T) {
	t.Parallel()

	conn, err := Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	for name, query := range map[string]string{
		"all":          listMessagesBySession,
		"from summary": listMessagesBySessionFromSummary,
	} {
		plan := queryPlan(t, conn, strings.ReplaceAll(query, "?", "'x'"))
		require.Contains(t, plan, "idx_messages_session_created_at", name)
		require.NotContains(t, plan, "TEMP B-TREE", name)
	}
}
