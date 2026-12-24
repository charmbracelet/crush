package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// TestChannelRoutable covers the one filter channel pushes pass before
// reaching the TUI or the server's router: the server must be declared and
// opted in via --channels or channel_enabled.
func TestChannelRoutable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	wd := t.TempDir()
	cfgJSON, err := json.Marshal(map[string]any{"mcp": map[string]any{
		"flag":     map[string]any{"type": "http", "url": "http://127.0.0.1:0/mcp"},
		"config":   map[string]any{"type": "http", "url": "http://127.0.0.1:0/mcp", "channel_enabled": true},
		"declared": map[string]any{"type": "http", "url": "http://127.0.0.1:0/mcp"},
	}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(wd, "crush.json"), cfgJSON, 0o644))
	cfg, err := config.Init(t.Context(), wd, "", false)
	require.NoError(t, err)
	cfg.UpdateOverrides(func(o *config.RuntimeOverrides) { o.EnabledChannels = []string{"flag", "undeclared"} })

	require.True(t, channelRoutable(cfg, "flag"), "opted in via --channels")
	require.True(t, channelRoutable(cfg, "config"), "opted in via channel_enabled")
	require.False(t, channelRoutable(cfg, "declared"), "declared but not opted in")
	require.False(t, channelRoutable(cfg, "undeclared"), "opted in but not declared")
}
