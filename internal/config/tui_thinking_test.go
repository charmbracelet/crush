package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTUIOptionsIsThinkingHidden(t *testing.T) {
	t.Parallel()

	var unset *TUIOptions
	require.True(t, unset.IsThinkingHidden(), "nil options default to hidden")
	require.True(t, (&TUIOptions{}).IsThinkingHidden(), "unset option defaults to hidden")

	off := false
	require.False(t, (&TUIOptions{HideThinking: &off}).IsThinkingHidden())

	on := true
	require.True(t, (&TUIOptions{HideThinking: &on}).IsThinkingHidden())
}
