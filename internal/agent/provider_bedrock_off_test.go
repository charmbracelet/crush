//go:build nobedrock

package agent

import (
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestBedrockProviderDisabledAtBuildTime(t *testing.T) {
	t.Parallel()
	c := &coordinator{}

	_, err := c.buildBedrockProvider("", nil, "")
	require.ErrorContains(t, err, "disabled at build time")

	cfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderBedrock)}
	require.Equal(t, bedrockProviderName, servingProvider(cfg, catwalk.Model{}))
	require.Equal(t, "bedrock", bedrockProviderName)
}
