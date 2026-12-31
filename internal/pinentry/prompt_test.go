package pinentry

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestKeyLines(t *testing.T) {
	t.Parallel()

	require.Empty(t, Key{}.Lines())

	require.Equal(t, []string{
		"Number: D2760001240103040006123456780000",
		"Key: ABC1234567890DEF",
		"Holder: Test Key <test@example.com>",
	}, Key{
		CardNumber: "D2760001240103040006123456780000",
		KeyID:      "ABC1234567890DEF",
		Holder:     "Test Key <test@example.com>",
	}.Lines())

	// The fingerprint stands in when GPG reported no long key ID.
	require.Equal(t, []string{"Key: 0123ABCD"}, Key{Fingerprint: "0123ABCD"}.Lines())
}
