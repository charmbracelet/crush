//go:build nogoogle

package agent

import (
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestGoogleProviderDisabledAtBuildTime(t *testing.T) {
	t.Parallel()
	c := &coordinator{}

	_, err := c.buildGoogleProvider("", "", nil)
	require.ErrorContains(t, err, "disabled at build time")

	_, err = c.buildGoogleVertexProvider(nil, nil)
	require.ErrorContains(t, err, "disabled at build time")

	cfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderGemini)}
	require.Equal(t, googleProviderName, servingProvider(cfg, catwalk.Model{}))
	require.Equal(t, "google", googleProviderName)
}
