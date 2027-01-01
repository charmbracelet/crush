package skills

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTrustedRoots(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	repo := filepath.Join(root, "repo")
	outside := filepath.Join(root, "outside")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "shared"), 0o755))
	require.NoError(t, os.Mkdir(outside, 0o755))

	link := func(target, at string) string {
		require.NoError(t, os.MkdirAll(filepath.Dir(at), 0o755))
		require.NoError(t, os.Symlink(target, at))
		return at
	}
	escaping := link(outside, filepath.Join(repo, ".agents", "skills"))
	contained := link(filepath.Join(repo, "shared"), filepath.Join(repo, ".crush", "skills"))
	// The parent directory is the link here, not the root itself.
	viaParent := filepath.Join(link(outside, filepath.Join(repo, ".claude")), "skills")
	missing := filepath.Join(repo, ".cursor", "skills")
	global := link(outside, filepath.Join(root, "home", ".config", "crush", "skills"))

	got := TrustedRoots([]string{escaping, contained, viaParent, missing, global}, repo)
	require.Equal(t, []string{filepath.Join(repo, "shared"), missing, outside}, got)

	// Without a project every root is kept, resolved.
	require.Equal(t, []string{outside}, TrustedRoots([]string{escaping}, ""))
}

func TestNewManagerFromConfigKeepsOnlyTrustedRoots(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	repo := filepath.Join(root, "repo")
	outside := filepath.Join(root, "outside")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".agents"), 0o755))
	require.NoError(t, os.Mkdir(outside, 0o755))
	escaping := filepath.Join(repo, ".agents", "skills")
	require.NoError(t, os.Symlink(outside, escaping))
	global := filepath.Join(root, "global")

	mgr := NewManagerFromConfig(DiscoveryConfig{
		SkillsPaths: []string{escaping, global},
		WorkingDir:  repo,
	}, repo)
	t.Cleanup(mgr.Shutdown)

	require.Equal(t, []string{global}, mgr.ResolvedPaths())
	require.Equal(t, repo, mgr.WorkingDir())
}
