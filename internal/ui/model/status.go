package model

import (
	"image"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// DefaultStatusTTL is the default time-to-live for status messages.
const DefaultStatusTTL = 5 * time.Second

// keyedStatusTTL backstops messages shown with [Status.ShowKeyed], which
// normally stay up until their owner dismisses them.
const keyedStatusTTL = time.Hour

// badgeLeftInset is the number of cells between the status bar's left edge
// and the mode badge.
const badgeLeftInset = 1

// Status is the status bar and help model.
type Status struct {
	com      *common.Common
	hideHelp bool
	help     help.Model
	helpKm   help.KeyMap
	msg      util.InfoMsg

	// msgSeq identifies the message on screen; expiry timers carry it.
	msgSeq uint64
	// keyed maps the key of each message shown with ShowKeyed to its seq,
	// so Dismiss only clears it while it is still the one on screen.
	keyed map[string]uint64

	// hideKeys and hideMode leave out the help hints and the mode badge.
	hideKeys, hideMode bool

	// inputMode and permMode drive the mode badge shown before the help
	// hints.
	inputMode uiInputMode
	permMode  permission.PermissionMode
	// editorMode is the prompt's vim or Helix mode, empty in emacs mode.
	editorMode string
	// modeMenu is set where the badge opens the mode menu, so it shows in
	// normal mode too; modeMenuOpen is set while that menu is open.
	modeMenu, modeMenuOpen bool
	// badgeArea is where the last Draw put a mode badge that opens the
	// mode menu, or empty when it drew none or a message covered it.
	badgeArea image.Rectangle

	// classifying is set while the auto-mode classifier is deciding, and
	// spinFrame walks the spinner while it is.
	classifying bool
	spinFrame   int
	// badgeLit lights that badge, which is under the pointer.
	badgeLit bool
}

// ClassifierTick advances the classifier spinner one frame. The UI model
// forwards it to [Status.Tick] for as long as the animation is up.
type ClassifierTick struct{}

// classifierSpin frames are braille dots so a single cell still reads as
// activity.
var classifierSpin = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// classifierSpinInterval is deliberately unhurried: one cell needs little to
// look alive, and every frame is a redraw of the whole UI.
const classifierSpinInterval = 120 * time.Millisecond

// classifyingKey is the keyed-status slot the classifier occupies, so the
// animation is replaced by, rather than stacked under, whatever the
// classifier decides to say about the result.
const classifyingKey = "auto-mode-classifying"

// ShowClassifying reports that the auto-mode classifier is working: it puts
// an animated status on screen until [Status.StopClassifying]. Repeat calls
// while it is already up do nothing, so a burst of notifications cannot
// restart the animation or leak ticks.
func (s *Status) ShowClassifying() tea.Cmd {
	if s.classifying {
		return nil
	}
	s.classifying = true
	s.spinFrame = 0
	s.ShowKeyed(classifyingKey, util.InfoMsg{
		Type: util.InfoTypeInfo,
		Msg:  classifierMessage(s.spinFrame),
	})
	// The keyed message has an hour backstop; the classifier finishing is
	// what normally clears it.
	return tea.Tick(classifierSpinInterval, func(time.Time) tea.Msg { return ClassifierTick{} })
}

// classifierMessage is the status line for a given spinner frame.
func classifierMessage(frame int) string {
	return classifierSpin[frame%len(classifierSpin)] + " Asking the classifier…"
}

// Tick advances the spinner one frame and schedules the next, returning nil
// once the animation is no longer wanted so the tick chain ends.
func (s *Status) Tick() tea.Cmd {
	if !s.classifying {
		return nil
	}
	s.spinFrame = (s.spinFrame + 1) % len(classifierSpin)
	s.msg.Msg = classifierMessage(s.spinFrame)
	return tea.Tick(classifierSpinInterval, func(time.Time) tea.Msg { return ClassifierTick{} })
}

// Classifying reports whether the classifier status is on screen.
func (s *Status) Classifying() bool { return s.classifying }

// StopClassifying takes the classifier status off screen. It is a no-op when
// nothing is showing, including when another message has already replaced it.
func (s *Status) StopClassifying() {
	if !s.classifying {
		return
	}
	s.classifying = false
	s.Dismiss(classifyingKey)
}

// NewStatus creates a new status bar and help model.
func NewStatus(com *common.Common, km help.KeyMap) *Status {
	s := new(Status)
	s.com = com
	s.help = help.New()
	s.help.Styles = com.Styles.Help
	s.helpKm = km
	return s
}

// Show puts msg on screen and returns the command that retires it once its
// TTL, or [DefaultStatusTTL] if unset, has passed.
func (s *Status) Show(msg util.InfoMsg) tea.Cmd {
	if msg.Type == util.InfoTypeUpdate && s.msg.Type == util.InfoTypeError {
		// Both show up while Crush starts, and the update can wait.
		return nil
	}
	ttl := msg.TTL
	if ttl <= 0 {
		ttl = DefaultStatusTTL
	}
	s.msg = msg
	s.msgSeq++
	seq := s.msgSeq
	return tea.Tick(ttl, func(time.Time) tea.Msg {
		return util.ClearStatusMsg{Seq: seq}
	})
}

// ClearInfoMsg clears the message on screen if seq still identifies it.
func (s *Status) ClearInfoMsg(seq uint64) {
	if seq == s.msgSeq {
		s.msg = util.InfoMsg{}
	}
}

// ShowKeyed puts msg on screen until [Status.Dismiss] is called with the
// same key, with an hour as a backstop when msg carries no TTL.
func (s *Status) ShowKeyed(key string, msg util.InfoMsg) tea.Cmd {
	if msg.TTL <= 0 {
		msg.TTL = keyedStatusTTL
	}
	cmd := s.Show(msg)
	if s.keyed == nil {
		s.keyed = make(map[string]uint64)
	}
	s.keyed[key] = s.msgSeq
	return cmd
}

// Showing reports whether a message shown under key is still undismissed.
func (s *Status) Showing(key string) bool {
	_, ok := s.keyed[key]
	return ok
}

// Dismiss clears the message shown under key, unless another message has
// replaced it since.
func (s *Status) Dismiss(key string) {
	seq, ok := s.keyed[key]
	if !ok {
		return
	}
	delete(s.keyed, key)
	s.ClearInfoMsg(seq)
}

// SetMode sets the input mode and permission mode used for the mode badge.
func (s *Status) SetMode(mode uiInputMode, permMode permission.PermissionMode) {
	s.inputMode = mode
	s.permMode = permMode
}

// SetEditorMode sets the prompt's vim or Helix mode shown first in the
// badge, such as NORMAL or INSERT; empty shows none.
func (s *Status) SetEditorMode(mode string) {
	s.editorMode = mode
}

// SetModeMenu sets whether the mode badge opens the mode menu, and whether
// that menu is open.
func (s *Status) SetModeMenu(enabled, open bool) {
	s.modeMenu = enabled
	s.modeMenuOpen = open
}

// ModeBadgeContains reports whether x, y lies on the mode badge as last
// drawn, where that badge opens the mode menu.
func (s *Status) ModeBadgeContains(x, y int) bool {
	return image.Pt(x, y).In(s.badgeArea)
}

// HoverModeBadge lights the mode badge while x, y lies on it, reporting
// whether that changed.
func (s *Status) HoverModeBadge(x, y int) bool {
	lit := s.ModeBadgeContains(x, y)
	changed := lit != s.badgeLit
	s.badgeLit = lit
	return changed
}

// modeBadge renders the badges for the current modes: the prompt's vim or
// Helix mode, then the plan or permission mode, or an empty string in the
// default coding mode in emacs mode unless the badge opens the mode menu.
func (s *Status) modeBadge() string {
	var badges []string
	for _, b := range []string{s.editorBadge(), s.menuBadge()} {
		if b != "" {
			badges = append(badges, b)
		}
	}
	return strings.Join(badges, " ")
}

// editorBadge renders the prompt's vim or Helix mode, or an empty string in
// emacs mode.
func (s *Status) editorBadge() string {
	t := s.com.Styles
	switch s.editorMode {
	case "":
		return ""
	case "INSERT":
		return t.Status.EditorModeInsert.Render(s.editorMode)
	default:
		return t.Status.EditorModeNormal.Render(s.editorMode)
	}
}

// menuBadge renders the badge for the plan or permission mode. The default
// coding mode has none, unless the badge opens the mode menu.
func (s *Status) menuBadge() string {
	t := s.com.Styles
	// Mirror the editor prompt precedence: planning wins over YOLO, which
	// can be carried into plan mode.
	switch {
	case s.hideMode:
		return ""
	case s.inputMode == uiInputModePlan:
		return s.renderBadge(t.Status.ModeBadgePlan)
	case s.permMode == permission.PermissionModeSysadmin:
		return s.renderBadge(t.Status.ModeBadgeSysadmin)
	case s.permMode == permission.PermissionModeAuto:
		return s.renderBadge(t.Status.ModeBadgeAuto)
	case s.permMode == permission.PermissionModeYolo:
		return s.renderBadge(t.Status.ModeBadgeYolo)
	case s.modeMenu:
		return s.renderBadge(t.Status.ModeBadgeNormal)
	}
	return ""
}

// renderBadge renders a mode badge. Where the badge opens the mode menu it
// leads with a caret that points down, and up at the menu while it is open.
func (s *Status) renderBadge(badge lipgloss.Style) string {
	switch {
	case !s.modeMenu:
		return badge.String()
	case s.modeMenuOpen:
		return badge.SetString("▲", badge.Value()).String()
	default:
		return badge.SetString("▼", badge.Value()).String()
	}
}

// SetWidth sets the width of the status bar and help view.
func (s *Status) SetWidth(width int) {
	helpStyle := s.com.Styles.Status.Help
	horizontalPadding := helpStyle.GetPaddingLeft() + helpStyle.GetPaddingRight()
	s.help.SetWidth(width - horizontalPadding)
}

// ShowingAll returns whether the full help view is shown.
func (s *Status) ShowingAll() bool {
	return s.help.ShowAll
}

// ToggleHelp toggles the full help view.
func (s *Status) ToggleHelp() {
	s.help.ShowAll = !s.help.ShowAll
}

// SetHidden leaves out the help hints or the mode badge. Messages still show.
func (s *Status) SetHidden(keys, mode bool) {
	s.hideKeys, s.hideMode = keys, mode
}

// SetHideHelp sets whether the app is on the onboarding flow.
func (s *Status) SetHideHelp(hideHelp bool) {
	s.hideHelp = hideHelp
}

// Draw draws the status bar onto the screen, lighting the mode badge under
// the pointer.
func (s *Status) Draw(scr uv.Screen, area uv.Rectangle) {
	s.draw(scr, area)
	if s.badgeLit {
		common.PaintHover(scr, s.com.Styles, s.badgeArea)
	}
}

func (s *Status) draw(scr uv.Screen, area uv.Rectangle) {
	s.badgeArea = image.Rectangle{}
	badgeX := area.Min.X + badgeLeftInset
	if !s.hideHelp {
		helpStyle := s.com.Styles.Status.Help
		helpWidth := area.Dx() - helpStyle.GetPaddingLeft() - helpStyle.GetPaddingRight()
		badge := s.modeBadge()
		if badge != "" {
			// Shrink the hints so the badge does not push them past the
			// status area.
			helpWidth -= lipgloss.Width(badge) + 1 + badgeLeftInset
			if menu := s.menuBadge(); s.modeMenu && menu != "" {
				// Only the mode badge opens the menu, not the vim or Helix
				// badge before it.
				x := badgeX + lipgloss.Width(badge) - lipgloss.Width(menu)
				s.badgeArea = image.Rect(x, area.Min.Y, x+lipgloss.Width(menu), area.Min.Y+1)
			}
		}
		s.help.SetWidth(max(0, helpWidth))
		helpView := ""
		if !s.hideKeys {
			helpView = helpStyle.Render(s.help.View(keyhint.Wrap(s.helpKm)))
		}
		if badge != "" {
			// Indent the rows after the first so the expanded help lines up
			// with the hints on the badge row.
			indent := strings.Repeat(" ", badgeLeftInset+lipgloss.Width(badge)+1)
			helpView = strings.ReplaceAll(helpView, "\n", "\n"+indent)
			helpView = strings.Repeat(" ", badgeLeftInset) + badge + " " + helpView
		}
		uv.NewStyledString(helpView).Draw(scr, area)
	}

	// Render notifications
	if s.msg.IsEmpty() {
		return
	}

	t := s.com.Styles
	var indStyle, msgStyle lipgloss.Style
	// Mode banners lead with the mode badge, drawn where the badge next to
	// the help hints sits so it does not jump when the banner appears or
	// expires.
	modeBanner := false
	switch s.msg.Type {
	case util.InfoTypePlan:
		indStyle, msgStyle, modeBanner = t.Status.ModeBannerPlanBadge, t.Status.ModeBannerPlan, true
	case util.InfoTypeYolo:
		indStyle, msgStyle, modeBanner = t.Status.ModeBannerYoloBadge, t.Status.ModeBannerYolo, true
	case util.InfoTypeSysadmin:
		indStyle, msgStyle, modeBanner = t.Status.ModeBannerSysadminBadge, t.Status.ModeBannerSysadmin, true
	case util.InfoTypeAuto:
		indStyle, msgStyle, modeBanner = t.Status.ModeBannerAutoBadge, t.Status.ModeBannerAuto, true
	case util.InfoTypeCode:
		indStyle, msgStyle, modeBanner = t.Status.ModeBannerCodeBadge, t.Status.ModeBannerCode, true
	case util.InfoTypeError:
		indStyle, msgStyle = t.Status.ErrorIndicator, t.Status.ErrorMessage
	case util.InfoTypeWarn:
		indStyle, msgStyle = t.Status.WarnIndicator, t.Status.WarnMessage
	case util.InfoTypeUpdate:
		indStyle, msgStyle = t.Status.UpdateIndicator, t.Status.UpdateMessage
	case util.InfoTypeInfo:
		indStyle, msgStyle = t.Status.InfoIndicator, t.Status.InfoMessage
	case util.InfoTypeSuccess:
		indStyle, msgStyle = t.Status.SuccessIndicator, t.Status.SuccessMessage
	}

	ind := indStyle.String()
	indInset := 0
	// The message covers the badge next to the help hints; a mode banner
	// brings its own, which opens the menu the same way.
	s.badgeArea = image.Rectangle{}
	if modeBanner {
		ind = s.renderBadge(indStyle)
		indInset = badgeLeftInset
		if s.modeMenu {
			s.badgeArea = image.Rect(badgeX, area.Min.Y, badgeX+lipgloss.Width(ind), area.Min.Y+1)
		}
	}
	indWidth := lipgloss.Width(ind)
	msgPad := msgStyle.GetPaddingLeft() + msgStyle.GetPaddingRight()
	avail := max(0, area.Dx()-indWidth-msgPad-indInset)
	msg := strings.Join(strings.Split(s.msg.Msg, "\n"), " ")
	msg = ansi.Truncate(msg, avail, "…")
	if w := lipgloss.Width(msg); w < avail {
		msg += strings.Repeat(" ", avail-w)
	}
	info := msgStyle.Render(msg)

	// Draw the info message over the help view
	uv.NewStyledString(strings.Repeat(" ", indInset)+ind+info).Draw(scr, area)
}
