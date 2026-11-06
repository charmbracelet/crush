package agent

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRunRestoresArchivedSessionAfterValidation(t *testing.T) {
	c := newGateTestCoordinator(t, true)
	sess, err := c.sessions.Create(t.Context(), "archived")
	require.NoError(t, err)
	_, err = c.sessions.SetArchived(t.Context(), sess.ID, true)
	require.NoError(t, err)
	_, err = c.Run(t.Context(), sess.ID, "")
	require.ErrorIs(t, err, ErrEmptyPrompt)
	saved, err := c.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.True(t, saved.Archived)
	// The fixture's closed provider port fails the run, but a valid prompt
	// still restores the session before execution, including failed turns.
	_, err = c.Run(t.Context(), sess.ID, "Continue the conversation")
	require.Error(t, err)
	saved, err = c.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.False(t, saved.Archived)
}
