package model

import (
	"testing"

	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/crush/internal/sshaskpass"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/stretchr/testify/require"
)

// newCredentialReplayUI builds a UI whose desktop notifications are
// recorded, as a replayed credential prompt must not send another.
func newCredentialReplayUI() (*UI, *recordingNotifier) {
	ui := newTestUI()
	var responded bool
	ui.com.Workspace = sshTouchWorkspace{responded: &responded}
	notifier := &recordingNotifier{}
	ui.notifyBackend = notifier
	ui.caps.ReportFocusEvents = true
	return ui, notifier
}

// TestSSHPromptReplayKeepsDialog checks that the server replaying a
// pending prompt on attach neither reopens its dialog nor notifies again.
func TestSSHPromptReplayKeepsDialog(t *testing.T) {
	t.Parallel()
	ui, notifier := newCredentialReplayUI()

	req := sshaskpass.PromptRequest{ID: "p", Prompt: "user@host's password: "}
	ui.handleSSHPrompt(req)
	first := ui.dialog.Dialog(dialog.SSHID)
	require.NotNil(t, first)
	require.Len(t, notifier.sent, 1)

	require.Empty(t, ui.handleSSHPrompt(req))
	require.Same(t, first, ui.dialog.Dialog(dialog.SSHID), "a replay keeps the open dialog and its input")
	require.Len(t, notifier.sent, 1, "a replay sends no second notification")

	ui.handleSSHPrompt(sshaskpass.PromptRequest{ID: "q", Prompt: "user@host's password: "})
	require.NotSame(t, first, ui.dialog.Dialog(dialog.SSHID), "a new prompt replaces the dialog")
	require.Len(t, notifier.sent, 2)

	touch := sshaskpass.PromptRequest{ID: "t", Prompt: "Confirm user presence for key ED25519-SK"}
	ui.handleSSHPrompt(touch)
	require.Len(t, notifier.sent, 3)
	require.Empty(t, ui.handleSSHPrompt(touch))
	require.Len(t, notifier.sent, 3, "a replayed touch sends no second notification")
}

// TestPinentryPromptReplayKeepsDialog is TestSSHPromptReplayKeepsDialog
// for GPG prompts.
func TestPinentryPromptReplayKeepsDialog(t *testing.T) {
	t.Parallel()
	ui, notifier := newCredentialReplayUI()

	req := pinentry.PromptRequest{ID: "p", Prompt: "Unlock key", Kind: pinentry.KindPassphrase}
	ui.openPinentryDialog(req)
	first := ui.dialog.Dialog(dialog.PinentryID)
	require.NotNil(t, first)
	require.Len(t, notifier.sent, 1)

	require.Nil(t, ui.openPinentryDialog(req))
	require.Same(t, first, ui.dialog.Dialog(dialog.PinentryID), "a replay keeps the open dialog and its input")
	require.Len(t, notifier.sent, 1, "a replay sends no second notification")

	ui.openPinentryDialog(pinentry.PromptRequest{ID: "q", Prompt: "Unlock key", Kind: pinentry.KindPassphrase})
	require.NotSame(t, first, ui.dialog.Dialog(dialog.PinentryID), "a new prompt replaces the dialog")
	require.Len(t, notifier.sent, 2)
}
