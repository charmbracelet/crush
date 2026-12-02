package model

import (
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/common"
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

	// inputMode and permMode drive the mode badge shown before the help
	// hints.
	inputMode uiInputMode
	permMode  permission.PermissionMode

	// classifying is set while the auto-mode classifier is deciding, and
	// spinFrame walks the spinner while it is.
	classifying bool
	spinFrame   int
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

// modeBadge renders the badge for the current mode, or an empty string in
// the default coding mode.
func (s *Status) modeBadge() string {
	t := s.com.Styles
	// Mirror the editor prompt precedence: planning wins over YOLO, which
	// can be carried into plan mode.
	if s.inputMode == uiInputModePlan {
		return t.Status.ModeBadgePlan.String()
	}
	switch s.permMode {
	case permission.PermissionModeSysadmin:
		return t.Status.ModeBadgeSysadmin.String()
	case permission.PermissionModeAuto:
		return t.Status.ModeBadgeAuto.String()
	case permission.PermissionModeYolo:
		return t.Status.ModeBadgeYolo.String()
	}
	return ""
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

// SetHideHelp sets whether the app is on the onboarding flow.
func (s *Status) SetHideHelp(hideHelp bool) {
	s.hideHelp = hideHelp
}

// Draw draws the status bar onto the screen.
func (s *Status) Draw(scr uv.Screen, area uv.Rectangle) {
	if !s.hideHelp {
		helpStyle := s.com.Styles.Status.Help
		helpWidth := area.Dx() - helpStyle.GetPaddingLeft() - helpStyle.GetPaddingRight()
		badge := s.modeBadge()
		if badge != "" {
			// Shrink the hints so the badge does not push them past the
			// status area.
			helpWidth -= lipgloss.Width(badge) + 1 + badgeLeftInset
		}
		s.help.SetWidth(max(0, helpWidth))
		helpView := helpStyle.Render(s.help.View(s.helpKm))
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

	var indStyle lipgloss.Style
	var msgStyle lipgloss.Style
	// Mode banners show the same badge that sits next to the help hints, so
	// they honor the same left inset to keep the indicator from jumping when
	// the banner appears or expires.
	indInset := 0
	switch s.msg.Type {
	case util.InfoTypePlan:
		indStyle = s.com.Styles.Status.ModeBannerPlanBadge
		msgStyle = s.com.Styles.Status.ModeBannerPlan
		indInset = badgeLeftInset
	case util.InfoTypeYolo:
		indStyle = s.com.Styles.Status.ModeBannerYoloBadge
		msgStyle = s.com.Styles.Status.ModeBannerYolo
		indInset = badgeLeftInset
	case util.InfoTypeSysadmin:
		indStyle = s.com.Styles.Status.ModeBannerSysadminBadge
		msgStyle = s.com.Styles.Status.ModeBannerSysadmin
		indInset = badgeLeftInset
	case util.InfoTypeAuto:
		indStyle = s.com.Styles.Status.ModeBannerAutoBadge
		msgStyle = s.com.Styles.Status.ModeBannerAuto
		indInset = badgeLeftInset
	case util.InfoTypeCode:
		indStyle = s.com.Styles.Status.ModeBannerCodeBadge
		msgStyle = s.com.Styles.Status.ModeBannerCode
		indInset = badgeLeftInset
	case util.InfoTypeError:
		indStyle = s.com.Styles.Status.ErrorIndicator
		msgStyle = s.com.Styles.Status.ErrorMessage
	case util.InfoTypeWarn:
		indStyle = s.com.Styles.Status.WarnIndicator
		msgStyle = s.com.Styles.Status.WarnMessage
	case util.InfoTypeUpdate:
		indStyle = s.com.Styles.Status.UpdateIndicator
		msgStyle = s.com.Styles.Status.UpdateMessage
	case util.InfoTypeInfo:
		indStyle = s.com.Styles.Status.InfoIndicator
		msgStyle = s.com.Styles.Status.InfoMessage
	case util.InfoTypeSuccess:
		indStyle = s.com.Styles.Status.SuccessIndicator
		msgStyle = s.com.Styles.Status.SuccessMessage
	}

	ind := indStyle.String()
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
