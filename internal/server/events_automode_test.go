package server

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// TestWrapEventPermissionNotificationCarriesAutoModeFields checks the two
// fields a remote client needs to show auto mode working: why a call was
// refused, and that the classifier is busy rather than waiting on a human.
// Dropping either leaves a connected TUI silent while the server decides.
func TestWrapEventPermissionNotificationCarriesAutoModeFields(t *testing.T) {
	t.Parallel()

	denied := wrapEvent(pubsub.Event[permission.PermissionNotification]{
		Type: pubsub.CreatedEvent,
		Payload: permission.PermissionNotification{
			SessionID:  "s1",
			ToolCallID: "c1",
			Denied:     true,
			Reason:     "writes outside the repo need review",
		},
	})
	require.NotNil(t, denied)
	require.Equal(t, pubsub.PayloadTypePermissionNotification, denied.Type)

	var wire pubsub.Event[proto.PermissionNotification]
	require.NoError(t, json.Unmarshal(denied.Payload, &wire))
	require.True(t, wire.Payload.Denied)
	require.Equal(t, "writes outside the repo need review", wire.Payload.Reason)

	classifying := wrapEvent(pubsub.Event[permission.PermissionNotification]{
		Type: pubsub.CreatedEvent,
		Payload: permission.PermissionNotification{
			SessionID:   "s1",
			ToolCallID:  "c1",
			Classifying: true,
		},
	})
	wire = pubsub.Event[proto.PermissionNotification]{}
	require.NoError(t, json.Unmarshal(classifying.Payload, &wire))
	require.True(t, wire.Payload.Classifying, "a remote client must see the classifier working")
	require.False(t, wire.Payload.Granted, "classifying is not a decision")
	require.False(t, wire.Payload.Denied)
}
