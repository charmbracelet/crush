package tools

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRefuseMetadata(t *testing.T) {
	t.Parallel()

	for address, refused := range map[string]bool{
		"169.254.169.254:80":          true,
		"[::ffff:169.254.169.254]:80": true,
		"[fe80::1%en0]:80":            true,
		"[fd00:ec2::254]:80":          true,
		"127.0.0.1:80":                false,
		"10.0.0.1:80":                 false,
		"93.184.216.34:443":           false,
	} {
		err := refuseMetadata("tcp", address, nil)
		require.Equal(t, refused, err != nil, address)
	}
}

func TestURLOrigin(t *testing.T) {
	t.Parallel()

	require.Equal(t, "https://example.com", URLOrigin("https://Example.com/a?b"))
	require.Equal(t, "http://example.com:8080", URLOrigin("http://example.com:8080/"))
	require.NotEqual(t, URLOrigin("https://example.com"), URLOrigin("https://example.com@evil.com"))
}
