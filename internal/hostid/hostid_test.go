package hostid

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGet(t *testing.T) {
	t.Parallel()

	id := Get()
	if id == "" {
		t.Skip("this machine has no ID")
	}
	require.Equal(t, id, Get())
	if name, err := os.Hostname(); err == nil && name != "" {
		require.NotContains(t, id, name)
	}
}
