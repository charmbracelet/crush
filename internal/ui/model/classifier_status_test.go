package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/common"
)

func TestClassifierStatusAnimation(t *testing.T) {
	t.Parallel()

	status := NewStatus(common.DefaultCommon(nil), nil)

	cmd := status.ShowClassifying()
	require.NotNil(t, cmd, "showing the classifier status starts the animation")
	assert.True(t, status.Classifying())
	assert.Contains(t, status.msg.Msg, "Asking the classifier")
	assert.Nil(t, status.ShowClassifying(), "a second call must not restart the animation")

	frame := status.spinFrame
	require.NotNil(t, status.Tick())
	assert.NotEqual(t, frame, status.spinFrame, "a tick advances the spinner")

	status.StopClassifying()
	assert.False(t, status.Classifying())
	assert.Nil(t, status.Tick(), "the tick chain ends once the status is dismissed")
	assert.True(t, status.msg.IsEmpty(), "the status line is cleared")

	status.StopClassifying() // idempotent
}

func TestHandlePermissionNotificationClassifying(t *testing.T) {
	t.Parallel()

	ui := newBusyUI(&countingWorkspace{})

	cmd := ui.handlePermissionNotification(permission.PermissionNotification{
		SessionID:   "s1",
		ToolCallID:  "c1",
		Classifying: true,
	})
	require.NotNil(t, cmd, "the classifier status needs a tick to animate")
	assert.True(t, ui.status.Classifying())

	// A background session being classified must not paint over the one the
	// user is looking at.
	other := newBusyUI(&countingWorkspace{})
	assert.Nil(t, other.handlePermissionNotification(permission.PermissionNotification{
		SessionID:   "s2",
		Classifying: true,
	}))
	assert.False(t, other.status.Classifying())

	// The closing bracket clears the status, whether the classifier decided
	// or handed the call to a prompt.
	ui.handlePermissionNotification(permission.PermissionNotification{
		SessionID:  "s1",
		ToolCallID: "c1",
	})
	assert.False(t, ui.status.Classifying())
}
