package backend

import (
	"testing"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestLSPEndpoints_NoLSPManager guards against panics for a workspace whose app has no LSP manager.
func TestLSPEndpoints_NoLSPManager(t *testing.T) {
	t.Parallel()
	b := New(t.Context(), nil, "", nil)
	a := app.NewForTest(t.Context())
	t.Cleanup(a.ShutdownForTest)
	ws := &Workspace{ID: uuid.New().String(), Path: t.TempDir(), App: a}
	InsertWorkspaceForTest(b, ws)

	states, err := b.GetLSPStates(ws.ID)
	require.NoError(t, err)
	require.Empty(t, states)

	_, err = b.GetLSPDiagnostics(ws.ID, "gopls")
	require.ErrorIs(t, err, ErrLSPClientNotFound)

	_, err = b.GetLSPDiagnosticCounts(ws.ID, "gopls")
	require.ErrorIs(t, err, ErrLSPClientNotFound)
}
