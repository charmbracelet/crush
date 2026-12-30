package dialog

import (
	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"

	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// renderDialogHelp renders km's short help as one padded line that fits contentWidth, the dialog's inner width.
func renderDialogHelp(t *styles.Styles, h *help.Model, km help.KeyMap, contentWidth int) string {
	textWidth := max(0, contentWidth-t.Dialog.HelpView.GetHorizontalFrameSize())
	return t.Dialog.HelpView.Render(keyhint.ShortHelpLine(h, km.ShortHelp(), textWidth))
}

var onboardingQuit = key.NewBinding(key.WithKeys("ctrl+c"), key.WithHelp("ctrl+c", "quit"))

// renderStepHelp gives unframed onboarding steps the whole row for help.
// Reserve the last hint for quit, even when the step has no actions.
func renderStepHelp(t *styles.Styles, h *help.Model, km help.KeyMap, innerWidth, rowWidth int, onboarding bool) string {
	if !onboarding {
		return renderDialogHelp(t, h, km, innerWidth)
	}
	// Without a right border the final cell can hold a hint.
	style := t.Dialog.HelpView.UnsetPaddingRight()
	width := max(0, rowWidth-style.GetHorizontalFrameSize())
	// "enter connect • esc back • ctrl+c quit" needs 38 cells. Tighten
	// the separators before giving up an action on smaller screens.
	if width < 38 {
		compact := *h
		compact.ShortSeparator = " "
		h = &compact
	}
	quit := keyhint.ShortHelpLine(h, []key.Binding{onboardingQuit}, width)
	if quit == "" {
		return style.Render(keyhint.ShortHelpLine(h, km.ShortHelp(), width))
	}
	sep := h.Styles.ShortSeparator.Inline(true).Render(h.ShortSeparator)
	line := keyhint.ShortHelpLine(h, km.ShortHelp(), width-lipgloss.Width(sep+quit))
	if line == "" {
		return style.Render(quit)
	}
	return style.Render(line + sep + quit)
}
