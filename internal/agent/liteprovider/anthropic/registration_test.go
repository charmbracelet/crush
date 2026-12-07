//go:build liteprovider

package anthropic

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

// decodeRegistrationFixture routes a checked-in wrapper fixture through the
// fantasy provider-type registry, returning the concrete value that the
// effective init() registration produced.
func decodeRegistrationFixture(t *testing.T, name string) fantasy.ProviderOptionsData {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", "registration", name+".json"))
	require.NoError(t, err)

	options, err := fantasy.UnmarshalProviderOptions(map[string]json.RawMessage{
		Name: data,
	})
	require.NoError(t, err)

	got, ok := options[Name]
	require.True(t, ok, "no provider options decoded for %q", Name)
	return got
}
