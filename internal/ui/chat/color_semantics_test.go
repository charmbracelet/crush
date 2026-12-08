package chat

import (
	"testing"

	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

// TestToolIconStyleSemantics guards that each tool state maps to one
// consistent style: success, error, canceled, and permission are distinct,
// while streaming and running share the neutral pending style.
func TestToolIconStyleSemantics(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()

	require.Equal(t, sty.Tool.IconSuccess, toolIconStyle(&sty, ToolStatusSuccess))
	require.Equal(t, sty.Tool.IconError, toolIconStyle(&sty, ToolStatusError))
	require.Equal(t, sty.Tool.IconCancelled, toolIconStyle(&sty, ToolStatusCanceled))
	require.Equal(t, sty.Tool.IconPermission, toolIconStyle(&sty, ToolStatusAwaitingPermission))
	require.Equal(t, sty.Tool.IconPending, toolIconStyle(&sty, ToolStatusStreaming))
	require.Equal(t, sty.Tool.IconPending, toolIconStyle(&sty, ToolStatusRunning))

	require.NotEqual(t, toolIconStyle(&sty, ToolStatusAwaitingPermission), toolIconStyle(&sty, ToolStatusRunning),
		"a permission request must not look like an executing call")
}
