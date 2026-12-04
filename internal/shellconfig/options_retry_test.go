package shellconfig

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOption_RetryTuning(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option retry-max-attempts 5
option retry-initial-delay 1
option retry-max-delay 60`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, float64(5), opts["retry_max_attempts"])
	require.Equal(t, float64(1), opts["retry_initial_delay"])
	require.Equal(t, float64(60), opts["retry_max_delay"])
}
