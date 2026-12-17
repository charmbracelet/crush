package workspace

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// TestTranslateEvent_PermissionNotificationAutoMode checks a connected client
// rebuilds the auto-mode signal from the wire, so the classifier's status and
// refusal reason reach a TUI that is not in the server's process.
func TestTranslateEvent_PermissionNotificationAutoMode(t *testing.T) {
	t.Parallel()

	w := NewClientWorkspace(nil, proto.Workspace{})

	wire, err := json.Marshal(pubsub.Event[proto.PermissionNotification]{
		Type: pubsub.CreatedEvent,
		Payload: proto.PermissionNotification{
			SessionID:   "s1",
			ToolCallID:  "c1",
			Classifying: true,
		},
	})
	require.NoError(t, err)

	var incoming pubsub.Event[proto.PermissionNotification]
	require.NoError(t, json.Unmarshal(wire, &incoming))

	out := w.translateEvent(incoming)
	got, ok := out.(pubsub.Event[permission.PermissionNotification])
	require.True(t, ok, "expected pubsub.Event[permission.PermissionNotification], got %T", out)
	require.True(t, got.Payload.Classifying)
	require.Equal(t, "c1", got.Payload.ToolCallID)

	explained := pubsub.Event[proto.PermissionNotification]{
		Type: pubsub.CreatedEvent,
		Payload: proto.PermissionNotification{
			SessionID:  "s1",
			ToolCallID: "c1",
			Denied:     true,
			Reason:     "writes outside the repo need review",
		},
	}
	out = w.translateEvent(explained)
	got, ok = out.(pubsub.Event[permission.PermissionNotification])
	require.True(t, ok)
	require.True(t, got.Payload.Denied)
	require.Equal(t, "writes outside the repo need review", got.Payload.Reason)
}
