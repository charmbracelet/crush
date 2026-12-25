package model

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

// newTestUIForPermissions builds a UI with a chat, dialog overlay, and
// common context sufficient to exercise handlePermissionNotification.
func newTestUIForPermissions() *UI {
	u := newTestUI()
	u.dialog = dialog.NewOverlay()
	return u
}

func TestHandlePermissionNotification_RemoteGrantClosesDialog(t *testing.T) {
	t.Parallel()

	u := newTestUIForPermissions()
	perm := permission.PermissionRequest{
		ID:         "perm-1",
		ToolCallID: "tool-call-X",
		ToolName:   "bash",
	}
	u.dialog.OpenDialogWithGrace(dialog.NewPermissions(u.com, perm))
	require.True(t, u.dialog.ContainsDialog(dialog.PermissionsID))

	u.handlePermissionNotification(permission.PermissionNotification{
		ToolCallID: "tool-call-X",
		Granted:    true,
	})

	require.False(t, u.dialog.ContainsDialog(dialog.PermissionsID),
		"granted notification should close matching permissions dialog")
}

func TestHandlePermissionNotification_RemoteDenyClosesDialog(t *testing.T) {
	t.Parallel()

	u := newTestUIForPermissions()
	perm := permission.PermissionRequest{
		ID:         "perm-2",
		ToolCallID: "tool-call-Y",
	}
	u.dialog.OpenDialogWithGrace(dialog.NewPermissions(u.com, perm))

	u.handlePermissionNotification(permission.PermissionNotification{
		ToolCallID: "tool-call-Y",
		Denied:     true,
	})

	require.False(t, u.dialog.ContainsDialog(dialog.PermissionsID),
		"denied notification should close matching permissions dialog")
}

func TestHandlePermissionNotification_InitialPendingDoesNotClose(t *testing.T) {
	t.Parallel()

	u := newTestUIForPermissions()
	perm := permission.PermissionRequest{
		ID:         "perm-3",
		ToolCallID: "tool-call-Z",
	}
	u.dialog.OpenDialogWithGrace(dialog.NewPermissions(u.com, perm))

	// The initial notification published by permission.Request is
	// neither granted nor denied; it must not dismiss the dialog.
	u.handlePermissionNotification(permission.PermissionNotification{
		ToolCallID: "tool-call-Z",
	})

	require.True(t, u.dialog.ContainsDialog(dialog.PermissionsID),
		"initial pending notification must not close the dialog")
}

func TestHandlePermissionNotification_DifferentToolCallIDDoesNotClose(t *testing.T) {
	t.Parallel()

	u := newTestUIForPermissions()
	perm := permission.PermissionRequest{
		ID:         "perm-4",
		ToolCallID: "tool-call-A",
	}
	u.dialog.OpenDialogWithGrace(dialog.NewPermissions(u.com, perm))

	u.handlePermissionNotification(permission.PermissionNotification{
		ToolCallID: "tool-call-B",
		Granted:    true,
	})

	require.True(t, u.dialog.ContainsDialog(dialog.PermissionsID),
		"notification for unrelated tool call must not close the dialog")
}

// A plugin's tool can ask, and then call bash, which asks as well. The answer
// to the first request may only be heard once the second is on screen.
func TestHandlePermissionNotification_EarlierRequestOfTheCallDoesNotClose(t *testing.T) {
	t.Parallel()

	u := newTestUIForPermissions()
	second := permission.PermissionRequest{ID: "perm-6", ToolCallID: "tool-call-C"}
	u.dialog.OpenDialogWithGrace(dialog.NewPermissions(u.com, second))

	settled := permission.PermissionNotification{RequestID: "perm-5", ToolCallID: "tool-call-C", Granted: true}
	u.handlePermissionNotification(settled)
	require.True(t, u.dialog.ContainsDialog(dialog.PermissionsID),
		"nobody has answered the second request")

	settled.RequestID = second.ID
	u.handlePermissionNotification(settled)
	require.False(t, u.dialog.ContainsDialog(dialog.PermissionsID))
}

// permissionWorkspace is a countingWorkspace with the config the
// permissions dialog reads its diff mode from.
type permissionWorkspace struct {
	*countingWorkspace
}

func (permissionWorkspace) Config() *config.Config {
	return &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}
}

// permissionEvent is the event the workspace publishes when a tool asks for
// the permission with the given ID, and again whenever the request is
// replayed.
func permissionEvent(id string) pubsub.Event[permission.PermissionRequest] {
	return pubsub.Event[permission.PermissionRequest]{
		Type: pubsub.CreatedEvent,
		Payload: permission.PermissionRequest{
			ID:         id,
			SessionID:  "s1",
			ToolCallID: "tool-call-" + id,
			ToolName:   "bash",
		},
	}
}

func TestPermissionRequestReplayKeepsDialog(t *testing.T) {
	t.Setenv("CRUSH_PERMISSIONS_PIPED", "")
	u := newProgramStatusUI(t)
	u.com.Workspace = permissionWorkspace{u.com.Workspace.(*countingWorkspace)}
	notifier := &recordingNotifier{}
	u.notifyBackend = notifier
	u.caps.ReportFocusEvents = true
	u.notifyWindowFocused = false

	_, _ = u.Update(permissionEvent("perm-1"))
	dlg := u.dialog.Dialog(dialog.PermissionsID)
	require.NotNil(t, dlg)
	require.Len(t, notifier.sent, 1)

	// The server re-sends a pending request whenever a client reports its
	// session; the replay must keep the open dialog, with its scroll, diff
	// mode, and selected button, and not notify again.
	_, _ = u.Update(permissionEvent("perm-1"))
	require.Same(t, dlg, u.dialog.Dialog(dialog.PermissionsID))
	require.Len(t, notifier.sent, 1)

	_, _ = u.Update(permissionEvent("perm-2"))
	require.NotSame(t, dlg, u.dialog.Dialog(dialog.PermissionsID))
	require.Len(t, notifier.sent, 2)
}

// grantingWorkspace records the permission requests the user allowed.
type grantingWorkspace struct {
	*testWorkspace
	granted []string
}

func (w *grantingWorkspace) PermissionGrant(perm permission.PermissionRequest) bool {
	w.granted = append(w.granted, perm.ID)
	return true
}

// A permission button answers when a press on it is released over it, which
// also drops the second press of a double click. Letting go elsewhere, or
// releasing a press the grace period swallowed, answers nothing.
func TestPermissionButtonsActOnRelease(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	ws := &grantingWorkspace{testWorkspace: &testWorkspace{cfg: &config.Config{}}}
	u.com.Workspace = ws
	u.dialog.OpenDialogWithGrace(dialog.NewPermissions(u.com, permission.PermissionRequest{ID: "p", ToolName: "bash"}))
	allow := findPainted(t, u.View().Content, "Allow")
	press := tea.MouseClickMsg{X: allow.X, Y: allow.Y, Button: tea.MouseLeft}
	release := tea.MouseReleaseMsg{X: allow.X, Y: allow.Y, Button: tea.MouseLeft}

	// The answer is sent by the command Update returns.
	update := func(msg tea.Msg) {
		_, cmd := u.Update(msg)
		runCmdSync(cmd)
	}

	update(press)
	u.dialog.SetClock(func() time.Time { return time.Now().Add(time.Hour) })
	update(release)
	require.Empty(t, ws.granted, "the grace period swallowed the press")

	update(press)
	update(tea.MouseReleaseMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	require.Empty(t, ws.granted, "letting go off the button pressed answers nothing")

	update(press)
	update(release)
	require.Equal(t, []string{"p"}, ws.granted)
	require.False(t, u.dialog.ContainsDialog(dialog.PermissionsID))
	require.True(t, u.lastActivation.repeatedBy(press), "the release guards against a second press")
}

// permissionReplyWorkspace records the permission replies it gets.
type permissionReplyWorkspace struct {
	workspace.Workspace
	replies []string
}

func (w *permissionReplyWorkspace) PermissionGrant(p permission.PermissionRequest) bool {
	w.replies = append(w.replies, "grant "+p.ID)
	return true
}

func (w *permissionReplyWorkspace) PermissionGrantPersistent(p permission.PermissionRequest) bool {
	w.replies = append(w.replies, "session "+p.ID)
	return true
}

func (w *permissionReplyWorkspace) PermissionDeny(p permission.PermissionRequest) bool {
	w.replies = append(w.replies, "deny "+p.ID)
	return true
}

// A reply is a request to the server, so it must not run on the update loop.
func TestPermissionReplyDoesNotBlockUpdate(t *testing.T) {
	t.Parallel()

	for action, want := range map[dialog.PermissionAction]string{
		dialog.PermissionAllow:           "grant p1",
		dialog.PermissionAllowForSession: "session p1",
		dialog.PermissionDeny:            "deny p1",
	} {
		u := newTestUIForPermissions()
		ws := &permissionReplyWorkspace{}
		u.com.Workspace = ws
		cmd := u.handleDialogAction(dialog.ActionPermissionResponse{
			Permission: permission.PermissionRequest{ID: "p1"},
			Action:     action,
		})
		require.Empty(t, ws.replies)
		runCmdSync(cmd)
		require.Equal(t, []string{want}, ws.replies)
	}
}
