package fsext

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPathSetMemberBecomesSymlink verifies a member created later as a
// symlink is still matched by its target and by its own path.
func TestPathSetMemberBecomesSymlink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	member := filepath.Join(dir, "crush.json")
	set := NewPathSet(member)

	target := filepath.Join(dir, "real.json")
	require.NoError(t, os.WriteFile(target, []byte("{}"), 0o600))
	require.NoError(t, os.Symlink(target, member))

	require.True(t, set.Contains(member))
	require.True(t, set.Contains(target))
	require.False(t, set.Contains(filepath.Join(dir, "other.json")))
}
