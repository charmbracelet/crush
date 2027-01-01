package skills

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsProjectSkillPath(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	ws := filepath.Join(root, "ws")
	require.NoError(t, os.MkdirAll(filepath.Join(ws, ".agents", "skills"), 0o755))
	// The working directory as the user typed it, through a symlink.
	linkedWS := filepath.Join(root, "linked")
	require.NoError(t, os.Symlink(ws, linkedWS))

	physicalRoot := filepath.Join(ws, ".agents", "skills")
	require.True(t, isProjectSkillPath(physicalRoot, ws))
	require.True(t, isProjectSkillPath(physicalRoot, linkedWS), "physical root under a symlinked working dir")
	require.False(t, isProjectSkillPath(filepath.Join(root, "home", "skills"), ws))
	require.False(t, isProjectSkillPath(physicalRoot, ""))
}
