package proto

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVersionInfo_MissingProtocolDecodesAsZero(t *testing.T) {
	t.Parallel()

	var vi VersionInfo
	require.NoError(t, json.Unmarshal([]byte(`{"version":"v0.1.0"}`), &vi))
	require.Zero(t, vi.ProtocolVersion)
}
