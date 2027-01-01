package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWindowTitleCannotSendTerminalCommands(t *testing.T) {
	t.Parallel()

	require.Equal(t, "crush /src/a[2Jb", windowTitle("/src/a\x07\x1b[2Jb"))
	require.Equal(t, "crush /src/日本語 ✓", windowTitle("/src/日本語 ✓"))
}
