package shell

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPersistOutput_SkipsMissingSession(t *testing.T) {
	t.Parallel()

	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })

	messages := message.NewService(db.New(conn))

	missingID := uuid.New().String()
	err = PersistOutput(t.Context(), messages, missingID, "cat file.txt", "hello", 0, t.TempDir())
	require.NoError(t, err)

	stored, err := messages.List(t.Context(), missingID)
	require.NoError(t, err)
	require.Empty(t, stored)
}

func TestPersistOutput_NoOpForEmptySessionID(t *testing.T) {
	t.Parallel()

	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })

	messages := message.NewService(db.New(conn))

	require.NoError(t, PersistOutput(t.Context(), messages, "", "echo hi", "hi", 0, t.TempDir()))
}

func TestPersistOutput_PersistsForExistingSession(t *testing.T) {
	t.Parallel()

	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	messages := message.NewService(q)

	sess, err := sessions.Create(t.Context(), "shell test")
	require.NoError(t, err)

	err = PersistOutput(t.Context(), messages, sess.ID, "cat file.txt", "hello", 0, t.TempDir())
	require.NoError(t, err)

	stored, err := messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.Equal(t, message.User, stored[0].Role)
	shellParts := stored[0].ShellCommands()
	require.Len(t, shellParts, 1)
	require.Equal(t, "cat file.txt", shellParts[0].Command)
	require.Equal(t, "hello", shellParts[0].Output)
	require.Zero(t, shellParts[0].ExitCode)
}

func TestPersistOutput_HidesSecretsUnlessDisabled(t *testing.T) {
	t.Parallel()

	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })

	q := db.New(conn)
	sessions := session.NewService(q, conn)
	messages := message.NewService(q)
	sess, err := sessions.Create(t.Context(), "shell test")
	require.NoError(t, err)

	token := "ghp_" + strings.Repeat("a1B2", 9)
	command := "curl -H 'Authorization: Bearer " + token + "' x"
	require.NoError(t, PersistOutput(t.Context(), messages, sess.ID, command, "GITHUB_TOKEN="+token, 0, t.TempDir()))
	off := redact.WithEnabled(t.Context(), false)
	require.NoError(t, PersistOutput(off, messages, sess.ID, "env", "GITHUB_TOKEN="+token, 0, t.TempDir()))

	stored, err := messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Len(t, stored, 2)
	hidden := stored[0].ShellCommands()[0]
	require.NotContains(t, hidden.Command, token)
	require.NotContains(t, hidden.Output, token)
	require.Contains(t, hidden.Output, "GITHUB_TOKEN=[REDACTED:github-token#")
	require.Equal(t, "GITHUB_TOKEN="+token, stored[1].ShellCommands()[0].Output)
}

func TestPersistOutput_HidesSecretsInALongLineItCuts(t *testing.T) {
	t.Parallel()

	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	q := db.New(conn)
	sess, err := session.NewService(q, conn).Create(t.Context(), "shell test")
	require.NoError(t, err)
	messages := message.NewService(q)

	// One line, with a token across where the head is cut.
	token := "ghp_" + strings.Repeat("a1B2", 9)
	line := strings.Repeat("x", maxPersistedBytes/2-10) + " " + token + " " + strings.Repeat("y", maxPersistedBytes)
	require.NoError(t, PersistOutput(t.Context(), messages, sess.ID, "cat min.js", line, 0, t.TempDir()))

	stored, err := messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	out := stored[0].ShellCommands()[0].Output
	require.Less(t, len(out), len(line))
	require.NotContains(t, out, token[:12])
}
