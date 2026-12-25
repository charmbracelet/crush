package dialog

import (
	"slices"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
)

// Dialog sizing constants.
const (
	// defaultDialogMaxWidth is the maximum width for standard dialogs.
	defaultDialogMaxWidth = 70
	// defaultDialogHeight is the default height for standard dialogs.
	defaultDialogHeight = 20
	// titleContentHeight is the height of the title content line.
	titleContentHeight = 1
)

// dialogHelp orders short help as main action, esc, then the rest, so a narrow help line drops optional hints first.
func dialogHelp(action, esc key.Binding, rest ...key.Binding) []key.Binding {
	return append([]key.Binding{action, esc}, rest...)
}

// upDownKey is the help entry for moving through a list. Lists match
// their own up and down keys; this only describes them, the same way in
// every dialog.
func upDownKey(label string) key.Binding {
	return key.NewBinding(
		key.WithKeys("up", "down"),
		key.WithHelp("↑/↓", label),
	)
}

// escKey binds esc, and alt+esc which some terminals send for it, with a
// help label saying what esc does at that point. Every dialog builds its
// esc binding here so the keys cannot drift apart between dialogs.
func escKey(label string) key.Binding {
	return key.NewBinding(
		key.WithKeys("esc", "alt+esc"),
		key.WithHelp("esc", label),
	)
}

var (
	// CloseKey closes a dialog when nothing is lost by leaving.
	CloseKey = escKey("exit")
	// cancelKey is esc where leaving abandons something in progress,
	// such as a sign-in, a rename or unsaved edits.
	cancelKey = escKey("cancel")
	// backKey is esc where it returns to the previous step rather than
	// leaving the dialog.
	backKey = escKey("back")
)

// Action represents an action taken in a dialog after handling a message.
type Action any

// Activates reports whether a click that returned action acted on
// something.
func Activates(action Action) bool {
	switch action.(type) {
	case nil, ActionHighlight:
		// A click that acts on nothing leaves a quick next click on the
		// same cell to the dialog.
		return false
	}
	return true
}

// Dialog is a component that can be displayed on top of the UI.
type Dialog interface {
	// ID returns the unique identifier of the dialog.
	ID() string
	// HandleMsg processes a message and returns an action. An [Action] can be
	// anything and the caller is responsible for handling it appropriately.
	HandleMsg(msg tea.Msg) Action
	// Draw draws the dialog onto the provided screen within the specified area
	// and returns the desired cursor position on the screen.
	Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor
}

// LoadingDialog is a dialog that can show a loading state.
type LoadingDialog interface {
	StartLoading() tea.Cmd
	StopLoading()
}

// HoverDialog is a dialog that lights up what is under the pointer.
type HoverDialog interface {
	// Hover follows the pointer moving to x, y with no button down, and
	// reports whether that changed how the dialog is drawn.
	Hover(x, y int) bool
}

// Grace period constants for dialogs that open asynchronously and may
// receive in-flight keystrokes from a previously focused component.
const (
	// graceQuietPeriod is how long input must be quiet before the dialog
	// arms. Each absorbed keystroke resets this timer.
	graceQuietPeriod = 425 * time.Millisecond
	// graceMaxDelay is the absolute ceiling: the dialog always arms after
	// this duration regardless of input activity. Prevents auto-repeat
	// from keeping the dialog disarmed indefinitely.
	graceMaxDelay = 1500 * time.Millisecond
)

// Overlay manages multiple dialogs as an overlay.
type Overlay struct {
	dialogs []Dialog

	// grace guards the front dialog when it opened via OpenDialogWithGrace.
	grace inputGrace

	// Track recently closed dialog IDs so that reopening the same
	// dialog type can skip the grace period. This prevents rapid
	// successive dialogs (e.g. multiple permission prompts) from
	// each eating a keystroke.
	lastClosedID string
	lastClosedAt time.Time

	// now is the clock the grace period reads; nil means time.Now.
	now func() time.Time
}

// NewOverlay creates a new [Overlay] instance.
func NewOverlay(dialogs ...Dialog) *Overlay {
	return &Overlay{
		dialogs: dialogs,
	}
}

// SetClock replaces the clock the input grace period reads, so tests can
// move past the grace period without sleeping through it.
func (d *Overlay) SetClock(now func() time.Time) {
	d.now = now
}

// clock returns the current time on the overlay's clock.
func (d *Overlay) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

// HasDialogs checks if there are any active dialogs.
func (d *Overlay) HasDialogs() bool {
	return len(d.dialogs) > 0
}

// Hover follows the pointer moving to x, y with no button down over the
// front dialog, and reports whether that changed how it is drawn.
func (d *Overlay) Hover(x, y int) bool {
	if hd, ok := d.DialogLast().(HoverDialog); ok {
		return hd.Hover(x, y)
	}
	return false
}

// coverFront puts out the hover of the front dialog, which another dialog
// is about to cover. Only the front dialog follows the pointer, so what it
// lit would otherwise stay lit beneath.
func (d *Overlay) coverFront() {
	d.Hover(-1, -1)
}

// ContainsDialog checks if a dialog with the specified ID exists.
func (d *Overlay) ContainsDialog(dialogID string) bool {
	for _, dialog := range d.dialogs {
		if dialog.ID() == dialogID {
			return true
		}
	}
	return false
}

// OpenDialog opens a new dialog to the stack.
func (d *Overlay) OpenDialog(dialog Dialog) {
	d.coverFront()
	d.dialogs = append(d.dialogs, dialog)
	d.grace.stop()
}

// OpenDialogWithGrace opens a dialog with an input grace period. All
// keystrokes are absorbed until either the input has been quiet for
// graceQuietPeriod or graceMaxDelay has elapsed since opening, whichever
// comes first. Use this for dialogs that open asynchronously (e.g.
// permission prompts) where in-flight keystrokes from a previously
// focused component could act on the dialog before the user sees it.
//
// If the same dialog ID was just closed (within reopenGraceWindow),
// the grace period is skipped — the user is already focused on this
// dialog type and rapid successive prompts should not eat keystrokes.
func (d *Overlay) OpenDialogWithGrace(dialog Dialog) {
	now := d.clock()
	d.coverFront()
	d.dialogs = append(d.dialogs, dialog)

	// Skip grace when reopening the same dialog type immediately.
	if graceID(dialog) == d.lastClosedID && now.Sub(d.lastClosedAt) < reopenGraceWindow {
		d.grace.stop()
		return
	}
	d.grace.start(now)
}

// CloseDialog closes the dialog with the specified ID from the stack.
func (d *Overlay) CloseDialog(dialogID string) {
	for i, dialog := range d.dialogs {
		if dialog.ID() == dialogID {
			d.removeDialog(i)
			return
		}
	}
}

// CloseFrontDialog closes the front dialog in the stack.
func (d *Overlay) CloseFrontDialog() {
	if len(d.dialogs) == 0 {
		return
	}
	d.removeDialog(len(d.dialogs) - 1)
}

// reopenGraceWindow is how long after closing a dialog we consider
// a reopen of the same dialog ID to be "immediate" and skip grace.
const reopenGraceWindow = 500 * time.Millisecond

func (d *Overlay) removeDialog(idx int) {
	closed := d.dialogs[idx]
	if idx == len(d.dialogs)-1 {
		d.lastClosedID = graceID(closed)
		d.lastClosedAt = d.clock()
	}
	// slices.Delete zeroes the vacated slot, so the closed dialog is not
	// kept reachable through the backing array.
	d.dialogs = slices.Delete(d.dialogs, idx, idx+1)
	// Clear grace state when the front dialog changes.
	if idx == len(d.dialogs) {
		d.grace.stop()
	}
	d.pluginDialogsAfter(closed, idx == len(d.dialogs))
}

// Dialog returns the dialog with the specified ID, or nil if not found.
func (d *Overlay) Dialog(dialogID string) Dialog {
	for _, dialog := range d.dialogs {
		if dialog.ID() == dialogID {
			return dialog
		}
	}
	return nil
}

// DialogLast returns the front dialog, or nil if there are no dialogs.
func (d *Overlay) DialogLast() Dialog {
	if len(d.dialogs) == 0 {
		return nil
	}
	return d.dialogs[len(d.dialogs)-1]
}

// BringToFront brings the dialog with the specified ID to the front.
func (d *Overlay) BringToFront(dialogID string) {
	for i, dialog := range d.dialogs {
		if dialog.ID() == dialogID && i < len(d.dialogs)-1 {
			d.coverFront()
			// Move the dialog to the end of the slice
			d.dialogs = append(d.dialogs[:i], d.dialogs[i+1:]...)
			d.dialogs = append(d.dialogs, dialog)
			return
		}
	}
}

// Update handles dialog updates.
func (d *Overlay) Update(msg tea.Msg) tea.Msg {
	if len(d.dialogs) == 0 {
		return nil
	}

	// Keys, pastes and presses leave the pointer where it was, but what it
	// lit no longer matters: put it out until the pointer moves again. A
	// held press shows its own look instead.
	switch msg.(type) {
	case tea.KeyPressMsg, tea.PasteMsg, tea.MouseClickMsg:
		d.Hover(-1, -1)
	}

	// Absorb keystrokes and clicks during the grace period for async
	// dialogs, so one meant for the view beneath cannot answer them.
	switch msg.(type) {
	case tea.KeyPressMsg, tea.MouseClickMsg:
		if d.grace.absorb(d.clock()) {
			return nil
		}
	}

	dialog := d.recipient(msg)
	if dialog == nil {
		return nil
	}

	return dialog.HandleMsg(msg)
}

// StartLoading starts the loading state for the front dialog if it
// implements [LoadingDialog].
func (d *Overlay) StartLoading() tea.Cmd {
	dialog := d.DialogLast()
	if ld, ok := dialog.(LoadingDialog); ok {
		return ld.StartLoading()
	}
	return nil
}

// StopLoading stops the loading state for the front dialog if it
// implements [LoadingDialog].
func (d *Overlay) StopLoading() {
	dialog := d.DialogLast()
	if ld, ok := dialog.(LoadingDialog); ok {
		ld.StopLoading()
	}
}

// DrawCenterCursor draws the given string view centered in the screen area,
// adjusts the cursor position accordingly, and returns where it drew.
// Content larger than the area is clamped to fit.
func DrawCenterCursor(scr uv.Screen, area uv.Rectangle, view string, cur *tea.Cursor) uv.Rectangle {
	width, height := lipgloss.Size(view)
	// Clamp to available area so oversized dialogs don't draw outside bounds.
	width = min(width, area.Dx())
	height = min(height, area.Dy())
	center := common.CenterRect(area, width, height)
	if cur != nil {
		cur.X += center.Min.X
		cur.Y += center.Min.Y
	}
	uv.NewStyledString(view).Draw(scr, center)
	return center
}

// DrawCenter draws the given string view centered in the screen area.
func DrawCenter(scr uv.Screen, area uv.Rectangle, view string) {
	DrawCenterCursor(scr, area, view, nil)
}

// DrawOnboarding draws the given string view centered in the screen area.
func DrawOnboarding(scr uv.Screen, area uv.Rectangle, view string) {
	DrawOnboardingCursor(scr, area, view, nil)
}

// DrawOnboardingCursor draws the given string view positioned at the bottom
// left area of the screen, and returns where. Content larger than the area
// is clamped to fit.
func DrawOnboardingCursor(scr uv.Screen, area uv.Rectangle, view string, cur *tea.Cursor) uv.Rectangle {
	width, height := lipgloss.Size(view)
	// Clamp to available area so oversized dialogs don't draw outside bounds.
	width = min(width, area.Dx())
	height = min(height, area.Dy())
	bottomLeft := common.BottomLeftRect(area, width, height)
	if cur != nil {
		cur.X += bottomLeft.Min.X
		cur.Y += bottomLeft.Min.Y
	}
	uv.NewStyledString(view).Draw(scr, bottomLeft)
	return bottomLeft
}

// Draw renders the overlay and its dialogs.
func (d *Overlay) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	var cur *tea.Cursor
	for _, dialog := range d.dialogs {
		cur = dialog.Draw(scr, area)
	}
	return cur
}
