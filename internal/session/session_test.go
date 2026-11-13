package session

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/stretchr/testify/require"
)

func TestActivityPersistsWithoutMessages(t *testing.T) {
	for _, outcome := range []struct {
		name string
		err  error
	}{
		{"success", nil},
		{"failure", errors.New("model setup failed")},
		{"cancel", context.Canceled},
	} {
		t.Run(outcome.name, func(t *testing.T) {
			dataDir := t.TempDir()
			conn, err := db.Connect(t.Context(), dataDir)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Release(dataDir)) })
			sessions := NewService(db.New(conn), conn)
			root, err := sessions.Create(t.Context(), "root")
			require.NoError(t, err)
			require.Equal(t, root.CreatedAt, root.LastActivityAt)
			child, err := sessions.CreateTaskSession(t.Context(), "child", root.ID, "child")
			require.NoError(t, err)
			_, err = conn.ExecContext(t.Context(), "UPDATE sessions SET last_activity_at = 100, updated_at = 200")
			require.NoError(t, err)
			tracker := Activities(sessions)
			started := time.Now().Unix()
			release := tracker.Hold(child.ID)
			finish := tracker.Begin(child.ID)
			attempt := tracker.Begin(child.ID)
			attempt(errors.New("retry"))
			during, err := sessions.Get(t.Context(), root.ID)
			require.NoError(t, err)
			require.GreaterOrEqual(t, during.LastActivityAt, started)
			finish(outcome.err)
			release()
			for _, id := range []string{root.ID, child.ID} {
				// Reconstruct the service to prove the timestamp is on disk.
				saved, err := NewService(db.New(conn), conn).Get(t.Context(), id)
				require.NoError(t, err)
				require.GreaterOrEqual(t, saved.LastActivityAt, started)
				require.EqualValues(t, 200, saved.UpdatedAt)
				require.Zero(t, saved.MessageCount)
				require.NoError(t, sessions.Rename(t.Context(), id, "renamed"))
				renamed, err := sessions.Get(t.Context(), id)
				require.NoError(t, err)
				require.Equal(t, saved.LastActivityAt, renamed.LastActivityAt)
			}
		})
	}
}

func TestEstimatedUsageStateSurvivesFetchModifySave(t *testing.T) {
	dataDir := t.TempDir()
	t.Cleanup(func() {
		require.NoError(t, db.Release(dataDir))
		db.ResetPool()
	})

	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)

	sessions := NewService(db.New(conn), conn)

	created, err := sessions.Create(t.Context(), "test")
	require.NoError(t, err)
	created.PromptTokens = 100
	created.CompletionTokens = 50
	created.EstimatedUsage = true

	saved, err := sessions.Save(t.Context(), created)
	require.NoError(t, err)
	require.True(t, saved.EstimatedUsage)

	fetched, err := sessions.Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.True(t, fetched.EstimatedUsage)

	fetched.Todos = []Todo{{
		Content:    "Check estimate state",
		Status:     TodoStatusInProgress,
		ActiveForm: "Checking estimate state",
	}}

	updated, err := sessions.Save(t.Context(), fetched)
	require.NoError(t, err)
	require.True(t, updated.EstimatedUsage)

	refetched, err := sessions.Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.True(t, refetched.EstimatedUsage)
}

func TestSessionChannelPersists(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	t.Cleanup(func() {
		// Release only this test's pooled connection; a global
		// db.ResetPool() here would close the databases of tests still
		// running in parallel.
		require.NoError(t, db.Release(dataDir))
	})

	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	sessions := NewService(db.New(conn), conn)

	created, err := sessions.Create(t.Context(), "channel")
	require.NoError(t, err)
	updated, err := sessions.SetChannel(t.Context(), created.ID, "signal")
	require.NoError(t, err)
	require.Equal(t, "signal", updated.Channel)

	fetched, err := sessions.Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.Equal(t, "signal", fetched.Channel)
}

func TestRenameRejectsBlankTitles(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	t.Cleanup(func() {
		require.NoError(t, db.Release(dataDir))
	})

	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	sessions := NewService(db.New(conn), conn)

	created, err := sessions.Create(t.Context(), "Old")
	require.NoError(t, err)
	for _, title := range []string{"", " \t\n"} {
		require.ErrorIs(t, sessions.Rename(t.Context(), created.ID, title), ErrEmptyTitle, "title %q", title)
	}

	fetched, err := sessions.Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.Equal(t, "Old", fetched.Title)
}

func TestMCPServerDisabledRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	t.Cleanup(func() {
		require.NoError(t, db.Release(dataDir))
		db.ResetPool()
	})

	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)

	sessions := NewService(db.New(conn), conn)

	disabled, err := sessions.MCPDisabledServers(t.Context())
	require.NoError(t, err)
	require.Empty(t, disabled, "a new repository must default to the config")

	require.NoError(t, sessions.SetMCPServerDisabled(t.Context(), "docker", true))
	require.NoError(t, sessions.SetMCPServerDisabled(t.Context(), "serena", true))
	require.NoError(t, sessions.SetMCPServerDisabled(t.Context(), "docker", true), "disabling twice must be idempotent")

	disabled, err = sessions.MCPDisabledServers(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"docker", "serena"}, disabled)

	require.NoError(t, sessions.SetMCPServerDisabled(t.Context(), "docker", false))
	disabled, err = sessions.MCPDisabledServers(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"serena"}, disabled)

	// Enabling records an enabled override so a config-disabled server
	// stays enabled across restarts; disabling removes it again.
	enabled, err := sessions.MCPServersEnabled(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"docker"}, enabled)

	require.NoError(t, sessions.SetMCPServerDisabled(t.Context(), "docker", true))
	enabled, err = sessions.MCPServersEnabled(t.Context())
	require.NoError(t, err)
	require.Empty(t, enabled)
}

func TestEstimatedUsageStateCanBeClearedByExplicitSave(t *testing.T) {
	dataDir := t.TempDir()
	t.Cleanup(func() {
		require.NoError(t, db.Release(dataDir))
		db.ResetPool()
	})

	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)

	sessions := NewService(db.New(conn), conn)

	created, err := sessions.Create(t.Context(), "test")
	require.NoError(t, err)
	created.PromptTokens = 100
	created.CompletionTokens = 50
	created.EstimatedUsage = true

	saved, err := sessions.Save(t.Context(), created)
	require.NoError(t, err)
	require.True(t, saved.EstimatedUsage)

	saved.EstimatedUsage = false
	updated, err := sessions.Save(t.Context(), saved)
	require.NoError(t, err)
	require.False(t, updated.EstimatedUsage)

	refetched, err := sessions.Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.False(t, refetched.EstimatedUsage)
}

func TestSkillDisabledRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	t.Cleanup(func() {
		require.NoError(t, db.Release(dataDir))
		db.ResetPool()
	})

	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)

	sessions := NewService(db.New(conn), conn)

	disabled, err := sessions.SkillsDisabled(t.Context())
	require.NoError(t, err)
	require.Empty(t, disabled, "a new repository must default to the config")

	require.NoError(t, sessions.SetSkillDisabled(t.Context(), "charmtone", true, false))
	require.NoError(t, sessions.SetSkillDisabled(t.Context(), "pair", true, false))
	require.NoError(t, sessions.SetSkillDisabled(t.Context(), "charmtone", true, false), "disabling twice must be idempotent")

	disabled, err = sessions.SkillsDisabled(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"charmtone", "pair"}, disabled)

	// Re-enabling a skill the config does not disable records no enabled
	// override, so a later config disable still applies here.
	require.NoError(t, sessions.SetSkillDisabled(t.Context(), "pair", false, false))
	enabled, err := sessions.SkillsEnabled(t.Context())
	require.NoError(t, err)
	require.Empty(t, enabled)

	// Re-enabling a config-disabled skill records an enabled override so
	// it stays enabled across restarts; disabling removes it again.
	require.NoError(t, sessions.SetSkillDisabled(t.Context(), "charmtone", false, true))
	enabled, err = sessions.SkillsEnabled(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"charmtone"}, enabled)

	require.NoError(t, sessions.SetSkillDisabled(t.Context(), "charmtone", true, true))
	enabled, err = sessions.SkillsEnabled(t.Context())
	require.NoError(t, err)
	require.Empty(t, enabled)
}

func TestSaveDoesNotClobberChannelBinding(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	t.Cleanup(func() {
		// Release only this test's pooled connection; a global
		// db.ResetPool() here would close the databases of tests still
		// running in parallel.
		require.NoError(t, db.Release(dataDir))
	})

	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	sessions := NewService(db.New(conn), conn)

	created, err := sessions.Create(t.Context(), "channel")
	require.NoError(t, err)
	_, err = sessions.SetChannel(t.Context(), created.ID, "signal")
	require.NoError(t, err)

	// A fetch-modify-Save cycle whose snapshot predates the binding
	// must not clear it: UpdateSession no longer writes the channel,
	// SetSessionChannel owns it.
	created.Title = "renamed"
	saved, err := sessions.Save(t.Context(), created)
	require.NoError(t, err)
	require.Equal(t, "renamed", saved.Title)

	fetched, err := sessions.Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.Equal(t, "signal", fetched.Channel)
}

func TestDeletePrunesFailedActivityEntry(t *testing.T) {
	dataDir := t.TempDir()
	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Release(dataDir)) })
	sessions := NewService(db.New(conn), conn)
	sess, err := sessions.Create(t.Context(), "failed")
	require.NoError(t, err)
	finish := Activities(sessions).Begin(sess.ID)
	finish(errors.New("provider failed"))
	require.Equal(t, ActivityError, Activities(sessions).Snapshot()[sess.ID].State)
	require.NoError(t, sessions.Delete(t.Context(), sess.ID))
	require.Empty(t, Activities(sessions).Snapshot())
}

func TestActivityEndForDeletedSessionDoesNotLeak(t *testing.T) {
	for _, runErr := range []error{nil, errors.New("provider failed")} {
		dataDir := t.TempDir()
		conn, err := db.Connect(t.Context(), dataDir)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Release(dataDir)) })
		sessions := NewService(db.New(conn), conn)
		sess, err := sessions.Create(t.Context(), "deleted while active")
		require.NoError(t, err)
		finish := Activities(sessions).Begin(sess.ID)
		// This process refuses to delete an active session, but another
		// process sharing the database can.
		_, err = conn.ExecContext(t.Context(), "DELETE FROM sessions WHERE id = ?", sess.ID)
		require.NoError(t, err)
		finish(runErr)
		require.Empty(t, Activities(sessions).Snapshot())
	}
}
