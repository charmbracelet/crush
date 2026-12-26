package agent

import (
	"testing"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

func TestSessionHeaders(t *testing.T) {
	hash := session.HashID("session-1")

	t.Run("defaults only when the provider names no header", func(t *testing.T) {
		require.Equal(t, map[string]string{
			"x-session-id":       hash,
			"x-session-affinity": hash,
		}, sessionHeaders("session-1", ""))
	})

	t.Run("the provider's header is added beside the defaults", func(t *testing.T) {
		require.Equal(t, map[string]string{
			"x-session-id":         hash,
			"x-session-affinity":   hash,
			"x-litellm-session-id": hash,
		}, sessionHeaders("session-1", "x-litellm-session-id"))
	})

	t.Run("naming a default header changes nothing", func(t *testing.T) {
		require.Len(t, sessionHeaders("session-1", "x-session-id"), 2)
	})
}
