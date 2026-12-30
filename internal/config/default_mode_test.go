package config_test

import (
	"encoding/json"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/require"
)

func TestOptionsDefaultMode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		mode config.DefaultMode
		perm permission.PermissionMode
		plan bool
	}{
		{"", permission.PermissionModeNormal, false},
		{config.DefaultModeNormal, permission.PermissionModeNormal, false},
		{config.DefaultModeAuto, permission.PermissionModeAuto, false},
		{config.DefaultModeYolo, permission.PermissionModeYolo, false},
		{config.DefaultModeSysadmin, permission.PermissionModeSysadmin, false},
		{config.DefaultModePlan, permission.PermissionModeNormal, true},
	}
	for _, tt := range tests {
		o := &config.Options{DefaultMode: tt.mode}
		require.Equal(t, tt.perm, o.DefaultPermissionMode(), "mode %q", tt.mode)
		require.Equal(t, tt.plan, o.StartsInPlanMode(), "mode %q", tt.mode)
	}

	var nilOpts *config.Options
	require.Equal(t, permission.PermissionModeNormal, nilOpts.DefaultPermissionMode())
	require.False(t, nilOpts.StartsInPlanMode())
}

func TestOptionsDefaultModeFromJSON(t *testing.T) {
	t.Parallel()

	var cfg config.Config
	require.NoError(t, json.Unmarshal([]byte(`{"options":{"default_mode":"sysadmin"}}`), &cfg))
	require.Equal(t, config.DefaultModeSysadmin, cfg.Options.DefaultMode)
	require.NoError(t, cfg.ValidateDefaultMode())

	cfg = config.Config{}
	require.NoError(t, json.Unmarshal([]byte(`{"options":{"default_mode":"auto"}}`), &cfg))
	require.Equal(t, config.DefaultModeAuto, cfg.Options.DefaultMode)
	require.NoError(t, cfg.ValidateDefaultMode())
}

func TestConfigValidateDefaultMode(t *testing.T) {
	t.Parallel()

	for _, mode := range []config.DefaultMode{"", "normal", "auto", "yolo", "sysadmin", "plan"} {
		cfg := &config.Config{Options: &config.Options{DefaultMode: mode}}
		require.NoError(t, cfg.ValidateDefaultMode(), "mode %q should be valid", mode)
	}

	cfg := &config.Config{Options: &config.Options{DefaultMode: "code"}}
	err := cfg.ValidateDefaultMode()
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown default mode")
}

func TestShellConfigOptionDefaultMode(t *testing.T) {
	store := loadCrushSh(t, `option default-mode plan`)
	require.Equal(t, config.DefaultModePlan, store.Config().Options.DefaultMode)

	store = loadCrushSh(t, `option default-mode auto`)
	require.Equal(t, config.DefaultModeAuto, store.Config().Options.DefaultMode)
}

func TestShellConfigOptionDefaultModeRejectsInvalidValue(t *testing.T) {
	_, err := loadCrushShErr(t, `option default-mode bogus`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "expects normal, auto, yolo, sysadmin, or plan")
}
