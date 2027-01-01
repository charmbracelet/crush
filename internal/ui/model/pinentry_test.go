package model

import (
	"fmt"
	"testing"

	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/stretchr/testify/require"
)

func TestHandlePinentryEvent(t *testing.T) {
	t.Parallel()

	newUI := func() *UI {
		com := &common.Common{
			Workspace: &testWorkspace{},
			Styles:    &styles.Styles{},
		}
		return &UI{
			com:    com,
			status: NewStatus(com, nil),
		}
	}

	t.Run("tracks terminal handover state without a program", func(t *testing.T) {
		t.Parallel()

		ui := newUI()
		ui.handlePinentryEvent(pinentry.Event{Active: true, CtrlLRedraw: true})
		require.True(t, ui.pinentryActive)

		ui.handlePinentryEvent(pinentry.Event{})
		require.False(t, ui.pinentryActive)
	})

	t.Run("shows and clears the security key touch hint", func(t *testing.T) {
		t.Parallel()

		ui := newUI()
		ui.handlePinentryEvent(pinentry.Event{TouchPending: true})
		require.True(t, ui.pinentryTouchPending)
		require.Equal(t, pinentryTouchMessage, ui.status.msg.Msg)

		ui.handlePinentryEvent(pinentry.Event{})
		require.False(t, ui.pinentryTouchPending)
		require.True(t, ui.status.msg.IsEmpty())
	})

	t.Run("repeated events are idempotent", func(t *testing.T) {
		t.Parallel()

		ui := newUI()
		ui.handlePinentryEvent(pinentry.Event{TouchPending: true})
		ui.handlePinentryEvent(pinentry.Event{TouchPending: true})
		require.True(t, ui.pinentryTouchPending)
		require.Equal(t, pinentryTouchMessage, ui.status.msg.Msg)
	})
}

// TestPinentryTouchPrompt checks that a touch a server reports is shown as the
// hint, not as a dialog that asks for something, until that touch is over.
func TestPinentryTouchPrompt(t *testing.T) {
	t.Parallel()

	com := &common.Common{Workspace: &testWorkspace{}, Styles: &styles.Styles{}}
	ui := &UI{com: com, status: NewStatus(com, nil), dialog: dialog.NewOverlay()}
	touch := pinentry.PromptRequest{ID: "t", Kind: pinentry.KindTouch}
	require.NotNil(t, ui.handlePinentryPrompt(touch))
	require.Equal(t, pinentryTouchMessage, ui.status.msg.Msg)
	require.False(t, ui.dialog.HasDialogs())
	require.Nil(t, ui.handlePinentryPrompt(touch), "a reconnect sends it again")

	ui.handlePinentryNotification(pinentry.Notification{RequestID: "other"})
	require.Equal(t, pinentryTouchMessage, ui.status.msg.Msg)
	ui.handlePinentryNotification(pinentry.Notification{RequestID: "t"})
	require.True(t, ui.status.msg.IsEmpty())
}

// TestPinentryTouchClearKeepsNewerMessage checks that the touch landing
// does not wipe a status message that replaced the touch hint.
func TestPinentryTouchClearKeepsNewerMessage(t *testing.T) {
	t.Parallel()

	com := &common.Common{Workspace: &testWorkspace{}, Styles: &styles.Styles{}}
	ui := &UI{com: com, status: NewStatus(com, nil)}
	ui.handlePinentryEvent(pinentry.Event{TouchPending: true})
	ui.status.Show(util.InfoMsg{Type: util.InfoTypeInfo, Msg: "newer"})
	ui.handlePinentryEvent(pinentry.Event{})
	require.Equal(t, "newer", ui.status.msg.Msg)
}

// Both events of a dialog that came and went while an external editor held
// up the event loop are handled back to back, so their commands race. The
// terminal must end up with Crush whichever runs first.
func TestTerminalHandoverSettlesOnTheLatestEvent(t *testing.T) {
	t.Parallel()

	var h terminalHandover
	var calls []string
	settle := func() {
		h.settle(
			func(ctrlL bool) { calls = append(calls, fmt.Sprintf("release ctrlL=%v", ctrlL)) },
			func() { calls = append(calls, "restore") },
		)
	}
	open, closed := pinentry.Event{Active: true, CtrlLRedraw: true}, pinentry.Event{}

	h.want.Store(&open)
	h.want.Store(&closed)
	settle()
	settle()
	require.Empty(t, calls, "the dialog is already gone, so the terminal is never released")

	h.want.Store(&open)
	settle()
	h.want.Store(&closed)
	settle()
	settle()
	require.Equal(t, []string{"release ctrlL=true", "restore"}, calls)
}
