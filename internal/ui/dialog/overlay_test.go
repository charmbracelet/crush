package dialog

import (
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// stubDialog is a minimal Dialog for testing Overlay behavior.
type stubDialog struct {
	id       string
	received []tea.Msg
}

func (s *stubDialog) ID() string { return s.id }
func (s *stubDialog) HandleMsg(msg tea.Msg) Action {
	s.received = append(s.received, msg)
	return nil
}

func (s *stubDialog) Draw(uv.Screen, uv.Rectangle) *tea.Cursor { return nil }

func keyMsg(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: r, Text: string(r)}
}

// TestOverlay_GracePeriodSwallowsKeys verifies that all keystrokes
// arriving within the grace period after OpenDialogWithGrace are absorbed
// and never forwarded to the dialog.
func TestOverlay_GracePeriodSwallowsKeys(t *testing.T) {
	t.Parallel()

	d := &stubDialog{id: "test"}
	o := NewOverlay()
	o.OpenDialogWithGrace(d)

	for _, r := range []rune{'a', 's', 'd', 'x', 'z'} {
		o.Update(keyMsg(r))
	}
	require.Empty(t, d.received, "no keys should reach the dialog during grace period")
}

func TestOverlayGraceBlocksMouseApproval(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		d := newTestPermissions(t)
		o := NewOverlay()
		o.OpenDialogWithGrace(d)
		click := clickAt(paintedTextPoint(t, drawScreen(d, uv.Rect(0, 0, 100, 40)), "Allow"))
		require.Nil(t, o.Update(click), "queued clicks must not approve a new request")
		require.Nil(t, o.Update(tea.MouseMotionMsg{X: click.X, Y: click.Y}))
		time.Sleep(graceMaxDelay)
		require.IsType(t, ActionPermissionResponse{}, o.Update(click))
	})
}

func TestOverlayRestoresExposedDialogMouseActions(t *testing.T) {
	t.Parallel()
	for _, bringToFront := range []bool{false, true} {
		d := NewThemeNew(testCommon(), "base")
		o := NewOverlay(d)
		click := actionClick(t, d, "Cancel", 100, 40)
		o.OpenDialog(&stubDialog{id: "cover"})
		screen := uv.NewScreenBuffer(100, 40)
		o.Draw(screen, screen.Bounds())
		require.Nil(t, d.HandleMsg(click), "covered draws cannot rearm actions")
		if bringToFront {
			o.BringToFront(d.ID())
		} else {
			o.CloseFrontDialog()
		}
		require.Nil(t, o.Update(click), "focus does not rearm stale geometry")
		o.Draw(screen, screen.Bounds())
		require.IsType(t, ActionClose{}, o.Update(click))
	}
}

// TestOverlay_GracePeriodArmsAfterQuiet verifies that once input has been
// quiet for graceQuietPeriod, subsequent keys are forwarded normally.
func TestOverlay_GracePeriodArmsAfterQuiet(t *testing.T) {
	t.Parallel()

	d := &stubDialog{id: "test"}
	o := NewOverlay()
	o.OpenDialogWithGrace(d)

	// Backdate so both deadlines have elapsed.
	o.grace.openedAt = time.Now().Add(-graceMaxDelay - time.Millisecond)
	o.grace.lastInputAt = time.Now().Add(-graceQuietPeriod - time.Millisecond)

	o.Update(keyMsg('a'))
	require.Len(t, d.received, 1, "key after grace period should reach the dialog")
}

// TestOverlay_GracePeriodBurstExtendsQuietWindow verifies that a sustained
// burst of keystrokes keeps resetting the quiet timer, but the fixed
// ceiling (graceMaxDelay) eventually arms the dialog regardless.
func TestOverlay_GracePeriodBurstExtendsQuietWindow(t *testing.T) {
	t.Parallel()

	d := &stubDialog{id: "test"}
	o := NewOverlay()
	o.OpenDialogWithGrace(d)

	// Simulate keys arriving every 40ms (within graceQuietPeriod).
	// Each one resets the quiet timer, but we stay under graceMaxDelay.
	for range 5 {
		o.grace.lastInputAt = time.Now().Add(-40 * time.Millisecond)
		o.Update(keyMsg('a'))
	}
	require.Empty(t, d.received, "burst within max delay should be absorbed")

	// Now exceed the max delay ceiling. Even though lastInputAt is recent,
	// the fixed deadline forces arming.
	o.grace.openedAt = time.Now().Add(-graceMaxDelay - time.Millisecond)
	o.grace.lastInputAt = time.Now() // just typed, but max delay wins
	o.Update(keyMsg('b'))
	require.Len(t, d.received, 1, "key after max delay should reach dialog even during burst")
}

// TestOverlay_OpenDialogWithoutGraceHasNoGuard verifies that dialogs
// opened via OpenDialog (without grace) receive keys immediately.
func TestOverlay_OpenDialogWithoutGraceHasNoGuard(t *testing.T) {
	t.Parallel()

	d := &stubDialog{id: "test"}
	o := NewOverlay()
	o.OpenDialog(d)

	o.Update(keyMsg('a'))
	require.Len(t, d.received, 1, "dialog without grace should receive keys immediately")
}

// TestOverlay_GraceClearedOnClose verifies that closing the front dialog
// clears grace state so a subsequently opened dialog without grace is
// not affected.
func TestOverlay_GraceClearedOnClose(t *testing.T) {
	t.Parallel()

	d1 := &stubDialog{id: "first"}
	d2 := &stubDialog{id: "second"}
	o := NewOverlay()
	o.OpenDialogWithGrace(d1)

	// Close the grace dialog and open a normal one.
	o.CloseFrontDialog()
	o.OpenDialog(d2)

	o.Update(keyMsg('a'))
	require.Len(t, d2.received, 1, "new dialog after grace close should receive keys immediately")
}

// TestOverlay_CloseReleasesDialog verifies a closed dialog is not kept
// reachable through the stack's spare capacity.
func TestOverlay_CloseReleasesDialog(t *testing.T) {
	t.Parallel()

	o := NewOverlay()
	o.OpenDialog(&stubDialog{id: "first"})
	o.OpenDialog(&stubDialog{id: "second"})
	o.OpenDialog(&stubDialog{id: "third"})

	o.CloseFrontDialog()
	o.CloseDialog("first")
	require.Len(t, o.dialogs, 1)
	require.Equal(t, "second", o.dialogs[0].ID())
	for i, d := range o.dialogs[len(o.dialogs):cap(o.dialogs)] {
		require.Nilf(t, d, "spare slot %d still holds a closed dialog", i)
	}
}

// TestOverlay_NonKeyMessagesPassDuringGrace verifies that non-keypress
// messages (e.g. mouse, tick) are forwarded even during the grace period.
func TestOverlay_NonKeyMessagesPassDuringGrace(t *testing.T) {
	t.Parallel()

	d := &stubDialog{id: "test"}
	o := NewOverlay()
	o.OpenDialogWithGrace(d)

	o.Update(tea.MouseWheelMsg{})
	require.Len(t, d.received, 1, "non-key messages should pass through during grace")
}

// TestOverlay_ReopenSameDialogSkipsGrace verifies that when a dialog is
// closed and immediately reopened with the same ID (e.g. successive
// permission prompts), the grace period is skipped so the user can
// continue interacting without lost keystrokes.
func TestOverlay_ReopenSameDialogSkipsGrace(t *testing.T) {
	t.Parallel()

	d1 := &stubDialog{id: "permissions"}
	o := NewOverlay()
	o.OpenDialogWithGrace(d1)

	// Close and immediately reopen with the same ID.
	o.CloseDialog("permissions")
	d2 := &stubDialog{id: "permissions"}
	o.OpenDialogWithGrace(d2)

	// Keys should reach the new dialog immediately — no grace.
	o.Update(keyMsg('a'))
	require.Len(t, d2.received, 1, "reopened dialog with same ID should skip grace")
}

// TestOverlay_ReopenDifferentDialogKeepsGrace verifies that reopening a
// different dialog ID still gets the normal grace period.
func TestOverlay_ReopenDifferentDialogKeepsGrace(t *testing.T) {
	t.Parallel()

	d1 := &stubDialog{id: "permissions"}
	o := NewOverlay()
	o.OpenDialogWithGrace(d1)
	o.CloseDialog("permissions")

	d2 := &stubDialog{id: "other"}
	o.OpenDialogWithGrace(d2)

	o.Update(keyMsg('a'))
	require.Empty(t, d2.received, "different dialog ID should still have grace period")
}

// TestOverlay_ReopenAfterWindowExpiresKeepsGrace verifies that if enough
// time passes between close and reopen, the grace period applies normally.
func TestOverlay_ReopenAfterWindowExpiresKeepsGrace(t *testing.T) {
	t.Parallel()

	d1 := &stubDialog{id: "permissions"}
	o := NewOverlay()
	o.OpenDialogWithGrace(d1)
	o.CloseDialog("permissions")

	// Backdate the close time so it falls outside the reopen window.
	o.lastClosedAt = time.Now().Add(-reopenGraceWindow - time.Millisecond)

	d2 := &stubDialog{id: "permissions"}
	o.OpenDialogWithGrace(d2)

	o.Update(keyMsg('a'))
	require.Empty(t, d2.received, "reopened dialog after window expires should have grace")
}
