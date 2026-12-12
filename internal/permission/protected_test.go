package permission

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestProtectedPathsRefusedInEveryMode verifies that a request targeting a
// protected file is refused before any prompt in every mode, including
// through a symlink, while other targets are unaffected.
func TestProtectedPathsRefusedInEveryMode(t *testing.T) {
	t.Parallel()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	creds := filepath.Join(dir, "crush.json")
	require.NoError(t, os.WriteFile(creds, []byte("{}"), 0o600))
	link := filepath.Join(dir, "link.json")
	require.NoError(t, os.Symlink(creds, link))

	for _, mode := range []PermissionMode{PermissionModeNormal, PermissionModeYolo, PermissionModeSysadmin} {
		svc := NewPermissionService(dir, nil, nil, WithProtectedPaths(creds))
		svc.SetPermissionMode(mode)

		require.True(t, svc.Protected(creds))
		require.True(t, svc.Protected(link), "a symlink to a protected file is protected")
		require.False(t, svc.Protected(filepath.Join(dir, "other.json")))
		require.False(t, svc.Protected(""))

		for _, target := range []string{creds, link} {
			granted, err := svc.Request(t.Context(), CreatePermissionRequest{
				SessionID: "s", ToolName: "write", Action: "write", Path: dir, Target: target,
			})
			require.False(t, granted, "mode %v target %s", mode, target)
			require.True(t, errors.Is(err, ErrProtectedPath), "mode %v: %v", mode, err)
		}
		require.Empty(t, svc.ActiveRequests(), "no prompt is ever shown")
	}

	// Without protected paths nothing changes: sysadmin grants as before.
	svc := NewPermissionService(dir, nil, nil)
	svc.SetPermissionMode(PermissionModeSysadmin)
	granted, err := svc.Request(t.Context(), CreatePermissionRequest{SessionID: "s", Target: creds})
	require.NoError(t, err)
	require.True(t, granted)
}
