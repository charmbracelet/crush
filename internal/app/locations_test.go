package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/stretchr/testify/require"
)

// newLocationsTestApp builds an App with just the session service and a
// config store, enough to exercise the session directory resolver and move
// path without constructing providers, agents, or LSPs.
func newLocationsTestApp(t *testing.T) (*App, session.Service, string) {
	t.Helper()

	dataDir := t.TempDir()
	t.Cleanup(func() {
		require.NoError(t, db.Release(dataDir))
	})
	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	sessions := session.NewService(db.New(conn), conn)
	messages := message.NewService(db.New(conn))

	isolated := t.TempDir()
	t.Setenv("HOME", isolated)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(isolated, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(isolated, ".local", "share"))
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(isolated, ".config", "crush"))
	t.Setenv("CRUSH_GLOBAL_DATA", filepath.Join(isolated, ".local", "share", "crush"))

	base := t.TempDir()
	store, err := config.Load(t.Context(), base, t.TempDir(), false)
	require.NoError(t, err)

	app := &App{
		Sessions:    sessions,
		Messages:    messages,
		config:      store,
		sessionDirs: csync.NewMap[string, string](),
	}
	return app, sessions, store.BaseWorkingDir()
}

// TestSetSessionDirectoryMovesOnlyOneSession verifies that moving a session
// updates its row and cache without touching any other session.
func TestSetSessionDirectoryMovesOnlyOneSession(t *testing.T) {
	app, sessions, base := newLocationsTestApp(t)
	ctx := t.Context()

	one, err := sessions.CreateWithDirectory(ctx, "one", base)
	require.NoError(t, err)
	two, err := sessions.CreateWithDirectory(ctx, "two", base)
	require.NoError(t, err)
	require.Equal(t, base, app.SessionDir(one.ID))
	require.Equal(t, base, app.SessionDir(two.ID))

	target := t.TempDir()
	require.NoError(t, app.SetSessionDirectory(ctx, one.ID, target))
	require.Equal(t, target, app.SessionDir(one.ID))
	require.Equal(t, base, app.SessionDir(two.ID), "moving one session must not move another")

	fetched, err := sessions.Get(ctx, one.ID)
	require.NoError(t, err)
	require.Equal(t, target, fetched.Directory)

	// An empty directory moves the session back to the workspace base.
	require.NoError(t, app.SetSessionDirectory(ctx, one.ID, ""))
	require.Equal(t, base, app.SessionDir(one.ID))
}

// TestSessionDirFallsBackToBase verifies that sessions created before the
// directory column existed (NULL directory) report the base directory.
func TestSessionDirFallsBackToBase(t *testing.T) {
	app, sessions, base := newLocationsTestApp(t)

	legacy, err := sessions.Create(t.Context(), "legacy")
	require.NoError(t, err)
	require.Empty(t, legacy.Directory)
	require.Equal(t, base, app.SessionDir(legacy.ID))
}

// busyCoordinator overrides only IsSessionBusy; the embedded interface
// satisfies the rest of the coordinator contract for these tests.
type busyCoordinator struct {
	agent.Coordinator
	busy map[string]bool
}

func (c busyCoordinator) IsSessionBusy(sessionID string) bool {
	return c.busy[sessionID]
}

// TestSetSessionDirectoryQueuesWhileBusy verifies a busy session keeps its
// directory until the queued move is applied after the turn finishes.
func TestSetSessionDirectoryQueuesWhileBusy(t *testing.T) {
	app, sessions, base := newLocationsTestApp(t)
	ctx := t.Context()

	sess, err := sessions.CreateWithDirectory(ctx, "busy", base)
	require.NoError(t, err)

	app.AgentCoordinator = busyCoordinator{busy: map[string]bool{sess.ID: true}}

	target := t.TempDir()
	require.NoError(t, app.SetSessionDirectory(ctx, sess.ID, target))
	require.Equal(t, base, app.SessionDir(sess.ID), "a busy session must not move immediately")

	queued, ok := app.peekPendingMove(sess.ID)
	require.True(t, ok)
	require.Equal(t, target, queued)

	app.AgentCoordinator = busyCoordinator{}
	app.applyPendingMove(ctx, sess.ID)
	require.Equal(t, target, app.SessionDir(sess.ID))
	_, ok = app.peekPendingMove(sess.ID)
	require.False(t, ok, "applying a move must clear the queue")
}

// TestSetSessionDirectoryRecordsHiddenMessage verifies the model is told
// about the new directory through a hidden user message.
func TestSetSessionDirectoryRecordsHiddenMessage(t *testing.T) {
	app, sessions, base := newLocationsTestApp(t)
	ctx := t.Context()

	sess, err := sessions.CreateWithDirectory(ctx, "s", base)
	require.NoError(t, err)

	target := t.TempDir()
	require.NoError(t, app.SetSessionDirectory(ctx, sess.ID, target))

	msgs, err := app.Messages.List(ctx, sess.ID)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	require.Equal(t, message.User, msgs[0].Role)
	require.True(t, msgs[0].Content().Hidden)
	require.Contains(t, msgs[0].Content().Text, target)
}

// TestSkillsForDirDiscoversProjectSkills verifies a non-base location gets
// its own skills manager that discovers that directory's project skills.
func TestSkillsForDirDiscoversProjectSkills(t *testing.T) {
	app, _, base := newLocationsTestApp(t)
	app.Skills = skills.NewManager(nil, nil, nil, skills.WithWorkingDir(base))

	dir := t.TempDir()
	skillDir := filepath.Join(dir, ".agents", "skills", "local-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(skillDir, "SKILL.md"),
		[]byte("---\nname: local-skill\ndescription: A local skill.\n---\nBody.\n"),
		0o644,
	))

	mgr := app.skillsForDir(dir)
	require.NotNil(t, mgr)
	require.NotSame(t, app.Skills, mgr)
	require.Equal(t, dir, mgr.WorkingDir())

	var found bool
	for _, s := range mgr.AllSkills() {
		if s.Name == "local-skill" {
			found = true
			break
		}
	}
	require.True(t, found, "expected the location's project skill to be discovered")
}
