package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// loadCrushSh writes a crush.sh into an isolated project and loads it through
// the real config pipeline (discovery -> shell execution -> merge -> typed
// Config). Asserting on the resulting *config.Config is a black-box test of
// what a shell config command actually produces, and it stays valid across
// internal changes to how config is assembled.
func loadCrushSh(t *testing.T, script string) *config.ConfigStore {
	t.Helper()
	store, err := loadCrushShErr(t, script)
	require.NoError(t, err)
	return store
}

// loadCrushShErr is loadCrushSh without asserting success, for cases that are
// expected to fail at load time.
func loadCrushShErr(t *testing.T, script string) (*config.ConfigStore, error) {
	t.Helper()
	// Isolate from the developer's real global config so only the script
	// under test contributes. No t.Parallel(): these tests set env vars.
	isolated := t.TempDir()
	t.Setenv("HOME", isolated)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(isolated, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(isolated, ".local", "share"))
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(isolated, ".config", "crush"))
	t.Setenv("CRUSH_GLOBAL_DATA", filepath.Join(isolated, ".local", "share", "crush"))

	workDir := t.TempDir()
	dataDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "crushrc"), []byte(script), 0o644))

	return config.Load(t.Context(), workDir, dataDir, false)
}

func TestShellConfigPermissionsAllow(t *testing.T) {
	store := loadCrushSh(t, `permissions allow shell read`)

	require.NotNil(t, store.Config().Permissions)
	require.ElementsMatch(t, []string{"shell", "read"}, store.Config().Permissions.AllowedTools)
}

func TestShellConfigPermissionsAccumulateAndDedup(t *testing.T) {
	store := loadCrushSh(t, `permissions allow shell
permissions allow read
permissions allow shell`)

	require.Equal(t, []string{"shell", "read"}, store.Config().Permissions.AllowedTools)
}

func TestShellConfigPermissionsLegacyFlagFails(t *testing.T) {
	_, err := loadCrushShErr(t, `permissions --allow shell`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown subcommand")
}

func TestShellConfigPermissionsAllowRequiresTool(t *testing.T) {
	_, err := loadCrushShErr(t, `permissions allow`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "usage: permissions allow")
}

// deny hides tools from the agent by writing options.disabled_tools.
func TestShellConfigPermissionsDeny(t *testing.T) {
	store := loadCrushSh(t, `permissions deny shell sourcegraph
permissions deny shell`)

	require.Equal(t, []string{"shell", "sourcegraph"}, store.Config().Options.DisabledTools)
}

// When a tool is both allowed and denied, deny wins: the tool lands in
// disabled_tools which removes it from the agent entirely, regardless of
// its presence in the allow-list.
func TestShellConfigPermissionsDenyWinsOverAllow(t *testing.T) {
	store := loadCrushSh(t, `permissions allow shell read
permissions deny shell`)

	require.ElementsMatch(t, []string{"shell", "read"}, store.Config().Permissions.AllowedTools)
	require.Equal(t, []string{"shell"}, store.Config().Options.DisabledTools)

	// SetupAgents resolves the effective tool set; denied tools are excluded.
	cfg := store.Config()
	cfg.SetupAgents()
	require.NotContains(t, cfg.Agents[config.AgentCoder].AllowedTools, "shell")
	require.Contains(t, cfg.Agents[config.AgentCoder].AllowedTools, "read")
}

func TestShellConfigPermissionsSafeCommands(t *testing.T) {
	// A command line is one entry, so it is given as a single quoted word.
	store := loadCrushSh(t, `permissions safe "go build" "cargo check"
permissions safe "go vet"`)

	require.NotNil(t, store.Config().Permissions)
	require.Equal(t, []string{"go build", "cargo check", "go vet"},
		store.Config().Permissions.SafeCommands)
}

func TestShellConfigPermissionsBlockAndUnblock(t *testing.T) {
	store := loadCrushSh(t, `permissions block kubectl terraform
permissions unblock curl`)

	perms := store.Config().Permissions
	require.NotNil(t, perms)
	require.Equal(t, []string{"kubectl", "terraform"}, perms.BlockedCommands)
	require.Equal(t, []string{"curl"}, perms.AllowedCommands)
}

func TestShellConfigPermissionsCommandListsDedupe(t *testing.T) {
	store := loadCrushSh(t, `permissions block kubectl
permissions block kubectl
permissions safe "go build"
permissions safe "go build"`)

	perms := store.Config().Permissions
	require.Equal(t, []string{"kubectl"}, perms.BlockedCommands)
	require.Equal(t, []string{"go build"}, perms.SafeCommands)
}

func TestShellConfigPermissionsCommandListsCoexistWithTools(t *testing.T) {
	// The tool verbs and the command verbs write to different places and
	// must not tread on each other.
	store := loadCrushSh(t, `permissions allow read
permissions deny write
permissions safe "go build"
permissions block kubectl`)

	cfg := store.Config()
	require.Equal(t, []string{"read"}, cfg.Permissions.AllowedTools)
	require.Contains(t, cfg.Options.DisabledTools, "write")
	require.Equal(t, []string{"go build"}, cfg.Permissions.SafeCommands)
	require.Equal(t, []string{"kubectl"}, cfg.Permissions.BlockedCommands)
}

func TestShellConfigPermissionsUnknownSubcommand(t *testing.T) {
	_, err := loadCrushShErr(t, `permissions frobnicate shell`)
	require.Error(t, err)
}
