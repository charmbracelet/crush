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
	case nil:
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

// HoverDialog is a dialog that reacts to mouse hover. While one is open,
// the terminal must report all mouse motion events, not just clicks.
type HoverDialog interface {
	HandlesHover() bool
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

	// Grace period state for the front dialog. Only active when the
	// dialog was opened via OpenDialogWithGrace.
	graceOpenedAt    time.Time
	graceLastInputAt time.Time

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

// HandlesHover reports whether any open dialog reacts to mouse hover, in
// which case the terminal should report all mouse motion events.
func (d *Overlay) HandlesHover() bool {
	for _, dialog := range d.dialogs {
		if hd, ok := dialog.(HoverDialog); ok && hd.HandlesHover() {
			return true
		}
	}
	return false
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
	d.dialogs = append(d.dialogs, dialog)
	d.graceOpenedAt = time.Time{}
	d.graceLastInputAt = time.Time{}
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
	d.dialogs = append(d.dialogs, dialog)

	// Skip grace when reopening the same dialog type immediately.
	if dialog.ID() == d.lastClosedID && now.Sub(d.lastClosedAt) < reopenGraceWindow {
		d.graceOpenedAt = time.Time{}
		d.graceLastInputAt = time.Time{}
		return
	}

	d.graceOpenedAt = now
	d.graceLastInputAt = now
}

// OpenDialogBehind opens a dialog under the open ones, which keep the
// keyboard; alone, it opens like [Overlay.OpenDialogWithGrace].
// Opening behind leaves the front dialog's grace period untouched.
func (d *Overlay) OpenDialogBehind(dialog Dialog) {
	if len(d.dialogs) == 0 {
		d.OpenDialogWithGrace(dialog)
		return
	}
	d.dialogs = slices.Insert(d.dialogs, 0, dialog)
}

// inGracePeriod reports whether the front dialog is still within its
// input grace period. Returns false if no grace period is active.
func (d *Overlay) inGracePeriod() bool {
	if d.graceOpenedAt.IsZero() {
		return false
	}
	now := d.clock()
	if now.Sub(d.graceOpenedAt) >= graceMaxDelay {
		return false
	}
	if now.Sub(d.graceLastInputAt) >= graceQuietPeriod {
		return false
	}
	return true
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
	if idx == len(d.dialogs)-1 {
		d.lastClosedID = d.dialogs[idx].ID()
		d.lastClosedAt = d.clock()
	}
	// slices.Delete zeroes the vacated slot, so the closed dialog is not
	// kept reachable through the backing array.
	d.dialogs = slices.Delete(d.dialogs, idx, idx+1)
	// Clear grace state when the front dialog changes.
	if idx == len(d.dialogs) {
		d.graceOpenedAt = time.Time{}
		d.graceLastInputAt = time.Time{}
	}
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
		if dialog.ID() == dialogID {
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

	// Absorb keystrokes during the grace period for async dialogs.
	if _, ok := msg.(tea.KeyPressMsg); ok && d.inGracePeriod() {
		d.graceLastInputAt = d.clock()
		return nil
	}

	idx := len(d.dialogs) - 1 // active dialog is the last one
	dialog := d.dialogs[idx]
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

// DrawCenterCursor draws the given string view centered in the screen area and
// adjusts the cursor position accordingly. Content larger than the area is
// clamped to fit.
func DrawCenterCursor(scr uv.Screen, area uv.Rectangle, view string, cur *tea.Cursor) {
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
// left area of the screen. Content larger than the area is clamped to fit.
func DrawOnboardingCursor(scr uv.Screen, area uv.Rectangle, view string, cur *tea.Cursor) {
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
}

// Draw renders the overlay and its dialogs.
func (d *Overlay) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	return d.draw(scr, area, area, "")
}

// DrawDocked renders the overlay like [Overlay.Draw], except the dialog with
// the given ID draws into dockedArea instead of area. Use it for dialogs that
// share the screen with the content behind them (e.g. the docked interactive
// terminal) instead of covering it. The cursor, if any, comes from the
// front-most dialog, matching [Overlay.Draw].
func (d *Overlay) DrawDocked(scr uv.Screen, area, dockedArea uv.Rectangle, dockedID string) *tea.Cursor {
	return d.draw(scr, area, dockedArea, dockedID)
}

func (d *Overlay) draw(scr uv.Screen, area, dockedArea uv.Rectangle, dockedID string) *tea.Cursor {
	var cur *tea.Cursor
	for _, dialog := range d.dialogs {
		drawArea := area
		if dockedID != "" && dialog.ID() == dockedID {
			drawArea = dockedArea
		}
		cur = dialog.Draw(scr, drawArea)
	}
	return cur
}
