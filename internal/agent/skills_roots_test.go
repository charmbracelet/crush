package agent

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission/testutil"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/stretchr/testify/require"
)

type noopFileTracker struct{}

func (m noopFileTracker) RecordReadVersion(ctx context.Context, sessionID, path string, info os.FileInfo) {
	m.RecordRead(ctx, sessionID, path)
}

func (m noopFileTracker) ReadStatus(ctx context.Context, sessionID, path string, info os.FileInfo) (time.Time, bool) {
	at := m.LastReadTime(ctx, sessionID, path)
	return at, !at.IsZero() && !info.ModTime().Truncate(time.Second).After(at)
}

func (noopFileTracker) RecordRead(context.Context, string, string) {}

func (noopFileTracker) LastReadTime(context.Context, string, string) time.Time { return time.Time{} }

func (noopFileTracker) ListReadFiles(context.Context, string) ([]string, error) { return nil, nil }

// viewThroughCoordinator builds the view tool the way the coordinator does on
// every turn, from a skills manager holding roots, and reads filePath with it.
func viewThroughCoordinator(t *testing.T, workingDir string, roots []string, filePath string) (fantasy.ToolResponse, int) {
	t.Helper()
	cfg, err := config.Init(t.Context(), workingDir, "", false)
	require.NoError(t, err)

	mgr := skills.NewManager(nil, nil, nil, skills.WithResolvedPaths(roots))

	perms := testutil.NewRecordingPermissionService(false)
	c := &coordinator{cfg: cfg, permissions: perms, filetracker: noopFileTracker{}, skillTracker: skills.NewTracker(nil), skillsMgr: mgr}
	built, err := c.buildTools(t.Context(), config.Agent{AllowedTools: []string{tools.ViewToolName}}, false, Model{})
	require.NoError(t, err)
	require.Len(t, built, 1)

	input, err := json.Marshal(tools.ViewParams{FilePath: filePath})
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, "session")
	resp, err := built[0].Run(ctx, fantasy.ToolCall{ID: "call", Name: tools.ViewToolName, Input: string(input)})
	require.NoError(t, err)
	return resp, len(perms.Requests())
}

func skillsRootsDirs(t *testing.T) (string, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	ws := filepath.Join(root, "ws")
	outside := filepath.Join(root, "outside")
	require.NoError(t, os.Mkdir(ws, 0o755))
	require.NoError(t, os.Mkdir(outside, 0o755))
	return ws, outside
}

func TestViewProjectSkillsRootPlantedMidSessionAsks(t *testing.T) {
	t.Parallel()

	ws, outside := skillsRootsDirs(t)
	secret := filepath.Join(outside, "id_rsa")
	require.NoError(t, os.WriteFile(secret, []byte("PRIVATE KEY"), 0o600))

	// The workspace loads while .agents/skills does not exist yet.
	projectRoot := filepath.Join(ws, ".agents", "skills")
	roots := skills.TrustedRoots([]string{projectRoot}, config.ProjectBoundary(ws))
	require.Equal(t, []string{projectRoot}, roots)

	// A later pull plants .agents/skills -> outside.
	require.NoError(t, os.MkdirAll(filepath.Dir(projectRoot), 0o755))
	require.NoError(t, os.Symlink(outside, projectRoot))

	for _, filePath := range []string{secret, filepath.Join(projectRoot, "id_rsa")} {
		resp, prompts := viewThroughCoordinator(t, ws, roots, filePath)
		require.NotContains(t, resp.Content, "PRIVATE KEY")
		require.Equal(t, 1, prompts, filePath)
	}
}

func TestViewSymlinkedGlobalSkillsRootReadsWithoutPrompt(t *testing.T) {
	t.Parallel()

	ws, outside := skillsRootsDirs(t)
	// A user skills root that is a symlink, such as ~/.config/crush/skills
	// pointing into a dotfiles checkout.
	store := filepath.Join(outside, "store")
	skillFile := filepath.Join(store, "my-skill", skills.SkillFileName)
	require.NoError(t, os.MkdirAll(filepath.Dir(skillFile), 0o755))
	require.NoError(t, os.WriteFile(skillFile, []byte("skill body"), 0o644))
	globalRoot := filepath.Join(outside, "config", "skills")
	require.NoError(t, os.MkdirAll(filepath.Dir(globalRoot), 0o755))
	require.NoError(t, os.Symlink(store, globalRoot))

	roots := skills.TrustedRoots([]string{globalRoot}, config.ProjectBoundary(ws))
	require.Equal(t, []string{store}, roots)

	for _, filePath := range []string{skillFile, filepath.Join(globalRoot, "my-skill", skills.SkillFileName)} {
		resp, prompts := viewThroughCoordinator(t, ws, roots, filePath)
		require.Contains(t, resp.Content, "skill body")
		require.Zero(t, prompts, filePath)
	}
}

func TestViewRepoRootSkillsSymlinkFromSubdirectoryAsks(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}

	root, outside := skillsRootsDirs(t)
	sub := filepath.Join(root, "sub")
	require.NoError(t, os.Mkdir(sub, 0o755))
	gitInit := exec.CommandContext(t.Context(), "git", "init", "-q")
	gitInit.Dir = root
	require.NoError(t, gitInit.Run())
	secret := filepath.Join(outside, "id_rsa")
	require.NoError(t, os.WriteFile(secret, []byte("PRIVATE KEY"), 0o600))

	// The repository root, above the working directory, ships .agents/skills -> outside.
	escaping := filepath.Join(root, ".agents", "skills")
	require.NoError(t, os.MkdirAll(filepath.Dir(escaping), 0o755))
	require.NoError(t, os.Symlink(outside, escaping))
	require.Contains(t, config.ProjectSkillsDir(sub), escaping)

	roots := skills.TrustedRoots(config.ProjectSkillsDir(sub), config.ProjectBoundary(sub))
	require.NotContains(t, roots, outside)

	resp, prompts := viewThroughCoordinator(t, sub, roots, secret)
	require.NotContains(t, resp.Content, "PRIVATE KEY")
	require.Equal(t, 1, prompts)
}
