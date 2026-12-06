package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/home"
	"github.com/stretchr/testify/require"
)

func TestGlobalAgentsDirsEnvOverride(t *testing.T) {
	override := filepath.Join(t.TempDir(), "custom-agents")
	t.Setenv("CRUSH_AGENTS_DIR", override)

	require.Equal(t, []string{override}, GlobalAgentsDirs())
}

func TestGlobalAgentsDirsDefault(t *testing.T) {
	t.Setenv("CRUSH_AGENTS_DIR", "")

	require.Equal(
		t,
		[]string{filepath.Join(home.Config(), appName, "agents")},
		GlobalAgentsDirs(),
	)
}

func TestProjectAgentsDirsWalksToGitRoot(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}

	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	root := filepath.Join(base, "repo")
	cwd := filepath.Join(root, "a", "b", "c")
	require.NoError(t, os.MkdirAll(cwd, 0o755))

	gitInit := exec.CommandContext(t.Context(), "git", "init", "-q")
	gitInit.Dir = root
	require.NoError(t, gitInit.Run())

	// Git-root first, working directory last: the last-wins merge lets the
	// most local agent file override monorepo-level ones.
	require.Equal(t, []string{
		filepath.Join(root, ".crush/agents"),
		filepath.Join(root, "a", ".crush/agents"),
		filepath.Join(root, "a", "b", ".crush/agents"),
		filepath.Join(cwd, ".crush/agents"),
	}, ProjectAgentsDirs(cwd))
}

// TestSetDefaultsAgentsPathsOrderAndDedup pins the discovery order:
// user-configured paths, then the global directory, then project directories.
// A global directory already present in the user list is not added twice.
func TestSetDefaultsAgentsPathsOrderAndDedup(t *testing.T) {
	global := t.TempDir()
	t.Setenv("CRUSH_AGENTS_DIR", global)

	workingDir := t.TempDir()
	dataDir := t.TempDir()
	user := filepath.Join(t.TempDir(), "user-agents")
	project := ProjectAgentsDirs(workingDir)

	t.Run("global appended after user paths", func(t *testing.T) {
		cfg := &Config{Options: &Options{AgentsPaths: []string{user}}}
		cfg.setDefaults(workingDir, dataDir)

		want := append([]string{user, global}, project...)
		require.Equal(t, want, cfg.Options.AgentsPaths)
	})

	t.Run("existing global path is not duplicated", func(t *testing.T) {
		cfg := &Config{Options: &Options{AgentsPaths: []string{user, global}}}
		cfg.setDefaults(workingDir, dataDir)

		want := append([]string{user, global}, project...)
		require.Equal(t, want, cfg.Options.AgentsPaths)
	})
}
