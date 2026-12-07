package parity_test

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/parity"
)

// TestStreamPartFields guards the canonical view: if fantasy adds a field,
// this fails until Canonical and StreamPartFields account for it.
func TestStreamPartFields(t *testing.T) {
	t.Parallel()

	typ := reflect.TypeOf(fantasy.StreamPart{})
	names := make([]string, typ.NumField())
	for i := range typ.NumField() {
		names[i] = typ.Field(i).Name
	}

	assert.ElementsMatch(t, parity.StreamPartFields(), names)
}

// TestResponseFields guards the non-streaming canonical view the same way.
func TestResponseFields(t *testing.T) {
	t.Parallel()

	typ := reflect.TypeOf(fantasy.Response{})
	names := make([]string, typ.NumField())
	for i := range typ.NumField() {
		names[i] = typ.Field(i).Name
	}

	assert.ElementsMatch(t, parity.ResponseFields(), names)
}

func TestCanonicalRoundTrip(t *testing.T) {
	t.Parallel()

	parts := []fantasy.StreamPart{
		{
			Type:         fantasy.StreamPartTypeTextDelta,
			Delta:        "hi",
			FinishReason: fantasy.FinishReasonStop,
			Usage: fantasy.Usage{
				InputTokens:  1,
				OutputTokens: 2,
				TotalTokens:  3,
			},
			ReceivedAt: time.Now(),
		},
		{
			Type:  fantasy.StreamPartTypeError,
			Error: &fantasy.ProviderError{Message: "boom", ErrorType: "server_error", StatusCode: 500},
		},
		{
			Type: fantasy.StreamPartTypeWarnings,
			Warnings: []fantasy.CallWarning{{
				Type:    fantasy.CallWarningTypeOther,
				Message: "unsupported",
				Tool: fantasy.FunctionTool{
					Name:        "get_weather",
					InputSchema: map[string]any{"type": "object"},
				},
			}},
		},
	}

	path := filepath.Join(t.TempDir(), "roundtrip.golden")
	require.NoError(t, parity.WriteGolden(path, parts))
	decoded, err := parity.ReadGolden(path)
	require.NoError(t, err)
	assert.Equal(t, parity.Canonical(parts), decoded)
}
