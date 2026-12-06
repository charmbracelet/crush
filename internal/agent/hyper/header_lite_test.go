//go:build liteprovider

package hyper

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/openai"
)

var _ func(http.Header, *openai.ProviderMetadata) = HeaderFunc

func TestHeaderFuncSignatureLite(t *testing.T) {
	t.Parallel()

	header := http.Header{
		PrismModelIDHeader:            {"routed-model"},
		PrismModelNameHeader:          {"Routed Model"},
		PrismHypercreditSavingsHeader: {"12"},
		PrismDollarSavingsHeader:      {"0.42"},
	}
	metadata := &openai.ProviderMetadata{}
	HeaderFunc(header, metadata)

	var modelID string
	require.True(t, metadata.ExtraField(PrismModelIDField, &modelID))
	require.Equal(t, "routed-model", modelID)
	var savings string
	require.True(t, metadata.ExtraField(PrismDollarSavingsField, &savings))
	require.Equal(t, "0.42", savings)

	encoded, err := json.Marshal(metadata)
	require.NoError(t, err)
	require.NotEmpty(t, encoded)
}
