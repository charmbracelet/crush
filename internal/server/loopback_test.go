package server

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestCheckLoopback guards against `crush server` exposing its
// unauthenticated API beyond loopback without --allow-remote.
func TestCheckLoopback(t *testing.T) {
	t.Parallel()

	for host, ok := range map[string]bool{
		"tcp://127.0.0.1:8080":     true,
		"tcp://127.1.2.3:8080":     true,
		"tcp://[::1]:8080":         true,
		"http://127.0.0.1:8080":    true,
		"tcp://localhost:8080":     true,
		"unix:///tmp/crush.sock":   true,
		"tcp://0.0.0.0:8080":       false,
		"tcp://:8080":              false,
		"tcp://[::]:8080":          false,
		"tcp://192.168.1.10:8080":  false,
		"tcp://10.0.0.1:8080":      false,
		"tcp://[fe80::1%25lo]:80":  false,
		"tcp://203.0.113.5:8080":   false,
		"tcp://[2001:db8::1]:8080": false,
		"tcp4://127.0.0.1:8080":    true,
		"tcp6://[::1]:8080":        true,
		"tcp4://0.0.0.0:8080":      false,
		"tcp4://:8080":             false,
		"tcp6://[::]:8080":         false,
		"TCP4://0.0.0.0:8080":      false,
		"udp://127.0.0.1:8080":     false,
	} {
		hostURL, err := ParseHostURL(host)
		require.NoError(t, err, host)
		err = CheckLoopback(t.Context(), hostURL)
		if ok {
			require.NoError(t, err, host)
		} else {
			require.ErrorContains(t, err, "--allow-remote", host)
		}
	}
}
