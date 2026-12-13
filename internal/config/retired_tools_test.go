package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestUpgradeRetiredToolNames verifies config naming a retired tool applies
// to the tool that replaced it.
func TestUpgradeRetiredToolNames(t *testing.T) {
	t.Parallel()
	c := &Config{
		Options:     &Options{DisabledTools: []string{"multiedit", "bash"}},
		Permissions: &Permissions{AllowedTools: []string{"edit", "multiedit"}},
	}
	c.upgradeRetiredToolNames()
	require.Equal(t, []string{"edit", "bash"}, c.Options.DisabledTools)
	require.Equal(t, []string{"edit"}, c.Permissions.AllowedTools)
}
