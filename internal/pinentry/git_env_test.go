package pinentry

import (
	"slices"
	"testing"

	"github.com/charmbracelet/crush/internal/env"
	"github.com/stretchr/testify/require"
)

func TestGitWrapperEnvKeepsUserConfig(t *testing.T) {
	ConfigureIntegration(IntegrationConfig{WrapperPath: "/w", SocketPath: "/s"})
	t.Cleanup(DisableIntegration)

	base := []string{
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=user.email", "GIT_CONFIG_VALUE_0=me@example.com",
		"GIT_CONFIG_KEY_1=commit.gpgsign", "GIT_CONFIG_VALUE_1=false",
	}
	got := GitWrapperEnv(base)
	require.Contains(t, got, "GIT_CONFIG_COUNT=3")
	require.Contains(t, got, "GIT_CONFIG_KEY_2=gpg.program")
	require.Contains(t, got, "GIT_CONFIG_VALUE_2=/w")

	// The shell hands its environment to the next command, with hardening
	// entries after ours: both are dropped, not stacked.
	next := env.Merge(base, env.Parse(append(slices.Clone(got),
		"GIT_CONFIG_COUNT=4", "GIT_CONFIG_KEY_3=core.fsmonitor", "GIT_CONFIG_VALUE_3=false")))
	require.Equal(t, got, GitWrapperEnv(next))

	require.Contains(t, GitWrapperEnv([]string{"GIT_CONFIG_COUNT=nope"}), "GIT_CONFIG_COUNT=1")
	require.Contains(t, GitWrapperEnv([]string{"GIT_CONFIG_COUNT=2000000000"}), "GIT_CONFIG_COUNT=1")
}
